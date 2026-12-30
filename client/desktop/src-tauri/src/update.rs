use crate::engine::Engine;
use serde_json::{json, Value};
use std::{
    future::Future,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
    time::Duration,
};
use tauri::Manager;
use tauri_plugin_updater::UpdaterExt;

#[derive(Default)]
pub struct UpdateControl {
    running: AtomicBool,
    cancelled: AtomicBool,
}
struct UpdateGuard(Arc<UpdateControl>);
impl Drop for UpdateGuard {
    fn drop(&mut self) {
        self.0.running.store(false, Ordering::SeqCst);
    }
}

async fn cancellable<F: Future>(control: &UpdateControl, future: F) -> Result<F::Output, String> {
    let mut future = Box::pin(future);
    loop {
        if control.cancelled.load(Ordering::SeqCst) {
            return Err("更新已取消，当前版本已保留".into());
        }
        if let Ok(result) = tokio::time::timeout(Duration::from_millis(100), &mut future).await {
            return Ok(result);
        }
    }
}

#[tauri::command]
pub fn cancel_app_update(app: tauri::AppHandle) {
    app.state::<Arc<UpdateControl>>()
        .cancelled
        .store(true, Ordering::SeqCst);
}

fn update_endpoint() -> Result<url::Url, String> {
    let origin = env!("JIESHANGAI_COMPILED_ORIGIN");
    let channel = if env!("JIESHANGAI_COMPILED_VERSION").contains("-test") {
        "beta"
    } else {
        "stable"
    };
    url::Url::parse(&format!(
        "{origin}/client-dist/updates/{channel}/latest.json"
    ))
    .map_err(|_| "更新地址无效".into())
}

#[tauri::command]
pub async fn check_app_update(app: tauri::AppHandle) -> Result<Value, String> {
    let updater = app
        .updater_builder()
        .endpoints(vec![update_endpoint()?])
        .map_err(|_| "更新配置无效")?
        .build()
        .map_err(|_| "更新配置无效")?;
    let update = tokio::time::timeout(Duration::from_secs(20), updater.check())
        .await
        .map_err(|_| "更新检查超时，当前版本仍可使用")?
        .map_err(|_| "更新服务暂不可用，当前版本仍可使用")?;
    Ok(match update {
        Some(update) => json!({"available":true,"version":update.version,"notes":update.body}),
        None => json!({"available":false}),
    })
}

#[cfg(any(windows, test))]
#[derive(Default)]
struct WindowsHandoff(AtomicBool);

#[cfg(any(windows, test))]
impl WindowsHandoff {
    fn before_exit(&self, stop: impl FnOnce()) {
        stop();
        self.0.store(true, Ordering::SeqCst);
    }

    fn recover(&self, start: impl FnOnce()) {
        if self.0.swap(false, Ordering::SeqCst) {
            start();
        }
    }
}

fn check_idle(state: &Value) -> Result<(), String> {
    if state["installTasks"].as_array().is_some_and(|tasks| {
        tasks
            .iter()
            .any(|task| task["busy"].as_bool() == Some(true))
    }) {
        return Err("请先完成或取消正在进行的助手安装".into());
    }
    if state["view"]["busy"].as_bool() == Some(true) {
        return Err("请等待当前操作完成，再更新接上AI。".into());
    }
    Ok(())
}

#[tauri::command]
pub async fn apply_app_update(
    app: tauri::AppHandle,
    version: String,
    confirm: bool,
) -> Result<(), String> {
    if !confirm {
        return Err("请先确认更新接上AI".into());
    }
    let control = app.state::<Arc<UpdateControl>>().inner().clone();
    if control.running.swap(true, Ordering::SeqCst) {
        return Err("更新正在进行，请稍后再试".into());
    }
    control.cancelled.store(false, Ordering::SeqCst);
    let _guard = UpdateGuard(control.clone());
    let engine = app.state::<Arc<Engine>>();
    check_idle(&engine.state())?;
    let builder = app.updater_builder();
    #[cfg(windows)]
    let handoff = Arc::new(WindowsHandoff::default());
    #[cfg(windows)]
    let builder = {
        // The default hook tears down the tray and windows before ShellExecuteW
        // can fail. Leave the UI intact until the installer has actually started.
        let worker = engine.inner().clone();
        let hook = handoff.clone();
        builder.on_before_exit(move || hook.before_exit(|| worker.stop_helper()))
    };
    let updater = builder
        .endpoints(vec![update_endpoint()?])
        .map_err(|_| "更新配置无效")?
        .build()
        .map_err(|_| "更新配置无效")?;
    let update = cancellable(
        &control,
        tokio::time::timeout(Duration::from_secs(20), updater.check()),
    )
    .await?
    .map_err(|_| "更新检查超时")?
    .map_err(|_| "更新服务暂不可用")?
    .ok_or("当前没有可安装的更新")?;
    if update.version != version {
        return Err("更新版本已变化，请重新检查".into());
    }
    let bytes = cancellable(&control, crate::payload::verified_payload(&app, &update)).await??;
    if control.cancelled.load(Ordering::SeqCst) {
        return Err("更新已取消，当前版本已保留".into());
    }
    engine.install_when_idle(|| {
        check_idle(&engine.state())?;
        if control.cancelled.load(Ordering::SeqCst) {
            return Err("更新已取消，当前版本已保留".into());
        }
        update.install(bytes).map_err(|_| {
            #[cfg(windows)]
            handoff.recover(|| engine.start_helper());
            "更新安装失败，当前版本已保留，请稍后重试。".to_string()
        })?;
        // Stop before releasing the reservation so a last-second command
        // cannot be accepted in the gap before restart.
        #[cfg(not(windows))]
        engine.stop();
        Ok(())
    })?;
    #[cfg(not(windows))]
    {
        app.restart();
    }
    #[cfg(windows)]
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn only_a_failed_handoff_restarts_the_helper_once() {
        use std::cell::Cell;
        let starts = Cell::new(0);
        let handoff = WindowsHandoff::default();
        let recover = || handoff.recover(|| starts.set(starts.get() + 1));
        recover(); // e.g. extraction failed, the helper still runs
        assert_eq!(starts.get(), 0);
        let stops = Cell::new(0);
        handoff.before_exit(|| stops.set(stops.get() + 1));
        assert_eq!(stops.get(), 1);
        recover(); // installer could not start
        recover();
        assert_eq!(starts.get(), 1);
    }

    #[test]
    fn a_new_install_during_download_prevents_handoff() {
        assert!(check_idle(&json!({"installTasks":[{"busy":true}]})).is_err());
        assert!(check_idle(&json!({"view":{"busy":true}})).is_err());
        assert!(check_idle(&json!({"installTasks":[{"busy":false}]})).is_ok());
        assert!(check_idle(&json!({})).is_ok());
    }
    #[test]
    fn cancellation_drops_pending_update() {
        let control = UpdateControl::default();
        control.cancelled.store(true, Ordering::SeqCst);
        let result =
            tauri::async_runtime::block_on(cancellable(&control, std::future::pending::<()>()));
        assert!(result.unwrap_err().contains("已取消"));
    }
    #[test]
    fn guard_releases_update_slot_after_error() {
        let control = Arc::new(UpdateControl::default());
        control.running.store(true, Ordering::SeqCst);
        {
            let _guard = UpdateGuard(control.clone());
        }
        assert!(!control.running.load(Ordering::SeqCst));
    }
}
