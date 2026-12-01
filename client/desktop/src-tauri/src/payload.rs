use std::{
    fs,
    fs::OpenOptions,
    hash::{DefaultHasher, Hash, Hasher},
    io::Write,
    path::Path,
    time::{Duration, Instant},
};
use tauri::{Emitter, Manager};
use tauri_plugin_updater::Update;

const MAX_BYTES: u64 = 512 * 1024 * 1024;

fn range_start(value: &str) -> Option<(u64, u64)> {
    let (range, total) = value.strip_prefix("bytes ")?.split_once('/')?;
    let (first, last) = range.split_once('-')?;
    let (first, last, total) = (
        first.parse::<u64>().ok()?,
        last.parse::<u64>().ok()?,
        total.parse::<u64>().ok()?,
    );
    (first <= last && last.checked_add(1) == Some(total) && total <= MAX_BYTES)
        .then_some((first, total))
}

async fn transfer(
    client: &reqwest::Client,
    url: url::Url,
    file: &Path,
    try_faster: bool,
    progress: impl Fn(u64, Option<u64>),
) -> Result<(), String> {
    let offset = fs::metadata(file).map(|m| m.len()).unwrap_or(0);
    if offset > MAX_BYTES {
        fs::remove_file(file).map_err(|e| e.to_string())?;
        return Err("已清理无效的下载缓存".into());
    }
    let mut req = client.get(url).header("Accept-Encoding", "identity");
    if offset > 0 {
        req = req.header("Range", format!("bytes={offset}-"));
    }
    let mut response = req.send().await.map_err(|e| e.to_string())?;
    let (mut received, total) = match response.status().as_u16() {
        200 => (0, response.content_length()),
        206 => {
            let (start, total) = response
                .headers()
                .get("content-range")
                .and_then(|v| v.to_str().ok())
                .and_then(range_start)
                .ok_or("无效的续传响应")?;
            if start != offset {
                return Err("续传位置不一致".into());
            }
            (offset, Some(total))
        }
        status => return Err(format!("下载源返回 {status}")),
    };
    if total.is_some_and(|n| n > MAX_BYTES) {
        return Err("更新包超过大小限制".into());
    }
    let mut out = OpenOptions::new()
        .create(true)
        .write(true)
        .append(received != 0)
        .truncate(received == 0)
        .open(file)
        .map_err(|e| e.to_string())?;
    let (mut window, mut window_start) = (received, Instant::now());
    while let Some(chunk) = response.chunk().await.map_err(|e| e.to_string())? {
        received += chunk.len() as u64;
        if received > total.unwrap_or(MAX_BYTES) {
            return Err("下载长度异常".into());
        }
        out.write_all(&chunk).map_err(|e| e.to_string())?;
        progress(received, total);
        if try_faster && window_start.elapsed() >= Duration::from_secs(20) {
            if (received - window) / window_start.elapsed().as_secs() < 64 * 1024 {
                return Err("正在切换下载源".into());
            }
            window = received;
            window_start = Instant::now();
        }
    }
    if total.is_some_and(|n| n != received) {
        return Err("下载中断".into());
    }
    Ok(())
}

fn download_client() -> Result<reqwest::Client, reqwest::Error> {
    if rustls::crypto::CryptoProvider::get_default().is_none() {
        let _ = rustls::crypto::ring::default_provider().install_default();
    }
    reqwest::Client::builder()
        .connect_timeout(Duration::from_secs(8))
        .read_timeout(Duration::from_secs(25))
        .build()
}

pub async fn verified_payload(app: &tauri::AppHandle, update: &Update) -> Result<Vec<u8>, String> {
    let dir = app
        .path()
        .app_cache_dir()
        .map_err(|e| e.to_string())?
        .join("updates");
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    let mut hash = DefaultHasher::new();
    update.signature.hash(&mut hash);
    let file = dir.join(format!("{:x}.part", hash.finish()));
    let client = download_client().map_err(|e| e.to_string())?;
    let mut sources = vec![update.download_url.clone()];
    if update.download_url.host_str() == Some("jieshangai.com")
        && update
            .download_url
            .path()
            .starts_with("/client-dist/updates/")
    {
        let mut mirror = update.download_url.clone();
        mirror
            .set_host(Some("dl.jieshangai.com"))
            .map_err(|e| e.to_string())?;
        sources.push(mirror);
    }
    // The original source may still be usable when a faster mirror is unavailable.
    sources.push(update.download_url.clone());
    let mut last_error = String::new();
    for (index, url) in sources.into_iter().enumerate() {
        if let Err(error) = transfer(&client, url, &file, index == 0, |received, total| {
            let _ = app.emit(
                "app-update-progress",
                serde_json::json!({"received":received,"total":total}),
            );
        })
        .await
        {
            if error == "下载源返回 416" {
                if let Ok(bytes) = fs::read(&file) {
                    if update.verify(&bytes).is_ok() {
                        let _ = fs::remove_file(&file);
                        return Ok(bytes);
                    }
                }
                let _ = fs::remove_file(&file);
            }
            last_error = error;
            continue;
        }
        let bytes = fs::read(&file).map_err(|e| e.to_string())?;
        let _ = fs::remove_file(&file);
        if update.verify(&bytes).is_ok() {
            return Ok(bytes);
        }
        last_error = "更新签名校验失败".into();
    }
    Err(format!("更新未完成，当前版本已保留：{last_error}"))
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn resumes_http_partial_and_handles_servers_ignoring_range() {
        use std::io::{BufRead, BufReader};
        use std::net::TcpListener;
        tauri::async_runtime::block_on(async {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let address = listener.local_addr().unwrap();
            let file = std::env::temp_dir().join(format!(
                "jai-update-test-{}-{}",
                std::process::id(),
                address.port()
            ));
            let task = std::thread::spawn(move || {
                for response in ["206 Partial Content\r\nContent-Range: bytes 3-5/6\r\nContent-Length: 3\r\n\r\ndef","200 OK\r\nContent-Length: 6\r\n\r\nghijkl"] {
                    let (mut socket,_)=listener.accept().unwrap();
                    let headers=BufReader::new(&socket).lines().map(Result::unwrap).take_while(|v|!v.is_empty()).collect::<Vec<_>>().join("\n").to_lowercase();
                    assert!(headers.contains("range: bytes=3-"));
                    write!(socket,"HTTP/1.1 {response}").unwrap();
                }
            });
            let client = download_client().unwrap();
            for expected in [b"abcdef", b"ghijkl"] {
                fs::write(&file, b"abc").unwrap();
                transfer(
                    &client,
                    format!("http://{address}").parse().unwrap(),
                    &file,
                    false,
                    |_, _| {},
                )
                .await
                .unwrap();
                assert_eq!(fs::read(&file).unwrap().as_slice(), expected);
            }
            task.join().unwrap();
            fs::remove_file(file).unwrap();
        });
    }
    #[test]
    fn accepts_only_complete_suffix_ranges() {
        assert_eq!(range_start("bytes 10-19/20"), Some((10, 20)));
        assert!(range_start("bytes 10-18/20").is_none());
        assert!(range_start("bytes 19-10/20").is_none());
    }
}
