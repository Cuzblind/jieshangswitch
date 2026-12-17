use serde::{Deserialize, Serialize};
use serde_json::json;
use std::{
    fs, io,
    path::PathBuf,
    sync::{Mutex, MutexGuard},
};
#[cfg(windows)]
use tauri::tray::{MouseButton, MouseButtonState, TrayIconEvent};
use tauri::{
    menu::MenuBuilder, tray::TrayIconBuilder, AppHandle, Emitter, Manager, State, WindowEvent,
};
use tauri_plugin_notification::NotificationExt;

const TRAY_ID: &str = "main-tray";
const PREFS_FILE: &str = "tray.json";
#[cfg(target_os = "macos")]
const CLOSE_HINT: &str = "可以从菜单栏重新打开或完全退出。";
#[cfg(not(target_os = "macos"))]
const CLOSE_HINT: &str = "可以从右下角托盘重新打开或完全退出。";

#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Serialize)]
#[serde(default, rename_all = "camelCase")]
pub struct TrayPrefs {
    close_to_tray: bool,
    notify: bool,
}

impl Default for TrayPrefs {
    fn default() -> Self {
        Self {
            close_to_tray: true,
            notify: true,
        }
    }
}

#[derive(Default, Deserialize, Serialize)]
#[serde(default, rename_all = "camelCase")]
struct Settings {
    #[serde(flatten)]
    prefs: TrayPrefs,
    close_hint_shown: bool,
}

pub struct TrayState {
    dir: Option<PathBuf>,
    settings: Mutex<Settings>,
}

impl TrayState {
    fn load(dir: Option<PathBuf>) -> Self {
        let settings = dir
            .as_ref()
            .and_then(|dir| fs::read(dir.join(PREFS_FILE)).ok())
            .and_then(|bytes| serde_json::from_slice(&bytes).ok())
            .unwrap_or_default();
        Self {
            dir,
            settings: Mutex::new(settings),
        }
    }

    fn settings(&self) -> MutexGuard<'_, Settings> {
        self.settings.lock().unwrap_or_else(|err| err.into_inner())
    }

    fn save(&self, settings: &Settings) -> io::Result<()> {
        let dir = self
            .dir
            .as_ref()
            .ok_or_else(|| io::Error::other("配置目录不可用"))?;
        fs::create_dir_all(dir)?;
        let mut file = tempfile::NamedTempFile::new_in(dir)?;
        serde_json::to_writer(&mut file, settings)?;
        file.persist(dir.join(PREFS_FILE))?;
        Ok(())
    }

    /// Saves first, then applies. A failed write keeps the previous choice
    /// and reports the failure, so a muted user is never silently un-muted.
    fn set(&self, prefs: TrayPrefs) -> Result<TrayPrefs, String> {
        let mut settings = self.settings();
        let candidate = Settings {
            prefs,
            close_hint_shown: settings.close_hint_shown,
        };
        self.save(&candidate)
            .map_err(|_| "没能保存后台运行设置，请检查磁盘空间或权限后再试".to_string())?;
        settings.prefs = prefs;
        Ok(settings.prefs)
    }

    fn show_hint_once(&self, show: impl FnOnce() -> Result<(), String>) {
        let mut settings = self.settings();
        if settings.prefs.notify && !settings.close_hint_shown && show().is_ok() {
            // Even if the directory is read-only, don't repeat the hint in this session.
            settings.close_hint_shown = true;
            let _ = self.save(&settings);
        }
    }
}

/// Preferences plus whether the tray icon really exists. Without an icon,
/// closing the window quits, so the settings page must not promise otherwise.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TrayView {
    #[serde(flatten)]
    prefs: TrayPrefs,
    available: bool,
}

#[tauri::command]
pub fn tray_prefs_get(app: AppHandle, state: State<'_, TrayState>) -> TrayView {
    TrayView {
        prefs: state.settings().prefs,
        available: app.tray_by_id(TRAY_ID).is_some(),
    }
}

#[tauri::command]
pub fn tray_prefs_set(
    app: AppHandle,
    state: State<'_, TrayState>,
    prefs: TrayPrefs,
) -> Result<TrayView, String> {
    Ok(TrayView {
        prefs: state.set(prefs)?,
        available: app.tray_by_id(TRAY_ID).is_some(),
    })
}

fn notification_text(title: &str, body: &str) -> (String, String) {
    (
        title.chars().take(120).collect(),
        body.chars().take(400).collect(),
    )
}

fn notify(app: &AppHandle, title: &str, body: &str) -> Result<(), String> {
    let (title, body) = notification_text(title, body);
    app.notification()
        .builder()
        .title(title)
        .body(body)
        .show()
        .map_err(|_| "无法发送系统通知".into())
}

#[tauri::command]
pub fn system_notify(
    app: AppHandle,
    state: State<'_, TrayState>,
    title: String,
    body: String,
) -> Result<(), String> {
    if !state.settings().prefs.notify {
        return Ok(());
    }
    notify(&app, &title, &body)
}

pub fn setup(app: &AppHandle) -> tauri::Result<()> {
    app.manage(TrayState::load(app.path().app_config_dir().ok()));
    let icon = app
        .default_window_icon()
        .ok_or_else(|| io::Error::other("缺少应用图标"))?;
    let menu = MenuBuilder::new(app)
        .text("tray-open", "打开接上AI")
        .text("tray-claude", "打开 Claude")
        .text("tray-codex", "打开 Codex")
        .separator()
        .text("tray-quit", "完全退出接上AI")
        .build()?;
    let tray = TrayIconBuilder::with_id(TRAY_ID)
        .icon(icon.clone())
        .tooltip("接上AI")
        .menu(&menu)
        .on_menu_event(|app, event| {
            let agent = match event.id().as_ref() {
                "tray-open" => return crate::focus(app),
                "tray-quit" => return app.exit(0),
                "tray-claude" => "claude",
                "tray-codex" => "codex",
                _ => return,
            };
            let _ = app.emit("tray-launch", json!({ "agent": agent }));
        });
    #[cfg(windows)]
    let tray = tray
        .show_menu_on_left_click(false)
        .on_tray_icon_event(|tray, event| {
            if matches!(
                event,
                TrayIconEvent::Click {
                    button: MouseButton::Left,
                    button_state: MouseButtonState::Up,
                    ..
                }
            ) {
                crate::focus(tray.app_handle());
            }
        });
    tray.build(app)?;
    Ok(())
}

pub fn on_window_event(window: &tauri::Window, event: &WindowEvent) {
    let WindowEvent::CloseRequested { api, .. } = event else {
        return;
    };
    let app = window.app_handle();
    // Never hide the last window if tray creation failed.
    if window.label() != "main" || app.tray_by_id(TRAY_ID).is_none() {
        return;
    }
    let state = app.state::<TrayState>();
    if !state.settings().prefs.close_to_tray {
        return;
    }
    api.prevent_close();
    if window.hide().is_ok() {
        state.show_hint_once(|| notify(app, "接上AI 仍在后台运行", CLOSE_HINT));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    #[test]
    fn missing_invalid_and_partial_settings_use_defaults() {
        let dir = tempdir().unwrap();
        let path = dir.path().join(PREFS_FILE);
        let load = || TrayState::load(Some(dir.path().to_owned()));
        assert_eq!(
            serde_json::to_value(load().settings().prefs).unwrap(),
            json!({"closeToTray": true, "notify": true})
        );
        fs::write(&path, "{").unwrap();
        assert_eq!(load().settings().prefs, TrayPrefs::default());
        fs::write(&path, r#"{"notify":false}"#).unwrap();
        let state = load();
        let settings = state.settings();
        assert!(settings.prefs.close_to_tray);
        assert!(!settings.prefs.notify);
        assert!(!settings.close_hint_shown);
    }

    #[test]
    fn preferences_round_trip_without_resetting_or_exposing_the_hint() {
        let dir = tempdir().unwrap();
        let config = dir.path().join("config");
        let state = TrayState::load(Some(config.clone()));
        state.show_hint_once(|| Ok(()));
        let prefs: TrayPrefs = serde_json::from_value(json!({
            "closeToTray": false, "notify": false, "closeHintShown": false
        }))
        .unwrap();
        assert_eq!(state.set(prefs), Ok(prefs));
        let saved: serde_json::Value =
            serde_json::from_slice(&fs::read(config.join(PREFS_FILE)).unwrap()).unwrap();
        assert_eq!(
            saved,
            json!({"closeToTray": false, "notify": false, "closeHintShown": true})
        );
        let reloaded = TrayState::load(Some(config));
        assert_eq!(
            serde_json::to_value(reloaded.settings().prefs).unwrap(),
            json!({"closeToTray": false, "notify": false})
        );
        reloaded.set(TrayPrefs::default()).unwrap();
        reloaded.show_hint_once(|| panic!("hint repeated after restart"));
    }

    #[test]
    fn muted_or_failed_hint_can_be_delivered_later_but_only_once() {
        let dir = tempdir().unwrap();
        let state = TrayState::load(Some(dir.path().to_owned()));
        state
            .set(TrayPrefs {
                notify: false,
                ..TrayPrefs::default()
            })
            .unwrap();
        state.show_hint_once(|| panic!("muted hint"));
        state.set(TrayPrefs::default()).unwrap();
        state.show_hint_once(|| Err("unavailable".into()));
        assert!(!state.settings().close_hint_shown);
        state.show_hint_once(|| Ok(()));
        assert!(state.settings().close_hint_shown);
        state.show_hint_once(|| panic!("repeated hint"));
    }

    #[test]
    fn failed_write_keeps_previous_choice_and_remembers_hint_for_this_session() {
        let file = tempfile::NamedTempFile::new().unwrap();
        for dir in [None, Some(file.path().to_owned())] {
            let state = TrayState::load(dir);
            assert!(state
                .set(TrayPrefs {
                    close_to_tray: false,
                    notify: false
                })
                .is_err());
            assert_eq!(state.settings().prefs, TrayPrefs::default());
            state.show_hint_once(|| Ok(()));
            state.show_hint_once(|| panic!("repeated hint"));
        }
    }

    #[test]
    fn notification_limits_count_characters_not_bytes() {
        assert_eq!(
            notification_text(&"接".repeat(121), &"🔔".repeat(401)),
            ("接".repeat(120), "🔔".repeat(400))
        );
        assert_eq!(
            notification_text("接上AI", "余额偏低"),
            ("接上AI".into(), "余额偏低".into())
        );
    }
}
