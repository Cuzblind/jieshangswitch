package clientruntime

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The central directory of a real package is a few hundred KB. Fetching it and
// the manifest in large windows keeps a version check to a handful of requests;
// the mirror answers 429 to the hundred-odd small reads archive/zip would make.
const (
	msixTailBytes   = 4 << 20
	msixWindowBytes = 256 << 10
)

// Version metadata stays in memory. Never substitute it for verification
// of the actual downloaded package, publisher or installation channel.
type msixProbeKey struct{ url, agent, arch string }
type msixProbe struct {
	url, etag string
	identity  msixIdentity
}

type remoteRange struct {
	previous       msixProbe
	finalURL, etag string
	unchanged      bool
	ctx            context.Context
	d              *toolDownloader
	raw            string
	start          int64
	data           []byte
	total          int64
	window         struct {
		start int64
		data  []byte
	}
}

func (r *remoteRange) fetch(start, end int64) (int64, []byte, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.raw, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "JieshangAI-Installer/0.2")
	suffix := start < 0
	if suffix {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d", start))
		if r.previous.etag != "" {
			req.Header.Set("If-None-Match", r.previous.etag)
		}
	} else {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end-1))
		if r.etag != "" {
			req.Header.Set("If-Range", r.etag)
		}
	}
	res, err := r.d.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	etag := res.Header.Get("ETag")
	var finalURL string
	if res.Request != nil && res.Request.URL != nil {
		finalURL = res.Request.URL.String()
	}
	if suffix && r.previous.etag != "" {
		if res.StatusCode == http.StatusNotModified && etag == r.previous.etag && finalURL == r.previous.url {
			r.unchanged = true
			return 0, nil, nil
		}
		if res.StatusCode == http.StatusNotModified || res.StatusCode == http.StatusPreconditionFailed || res.StatusCode == http.StatusBadRequest {
			// Some CDNs do not implement conditional ranges. Retry once
			// without the validator, never trust an ambiguous 304.
			res.Body.Close()
			r.previous = msixProbe{}
			return r.fetch(start, end)
		}
	}
	if res.StatusCode != http.StatusPartialContent {
		return 0, nil, fmt.Errorf("range status %d", res.StatusCode)
	}
	if suffix {
		_, size, _ := strings.Cut(res.Header.Get("Content-Range"), "/")
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || n <= 0 {
			return 0, nil, errors.New("invalid content range")
		}
		start, end = max(0, n+start), n
		r.finalURL = finalURL
		if strongDownloadETag(etag) {
			r.etag = etag
		}
	} else if r.etag != "" && etag != "" && etag != r.etag {
		return 0, nil, errors.New("package changed during version check")
	}
	total, actualEnd, ok := downloadRange(res, start)
	if !ok || actualEnd != end || end-start > msixTailBytes+msixWindowBytes || r.total != 0 && r.total != total {
		return 0, nil, errors.New("invalid content range")
	}
	r.total = total
	body, err := io.ReadAll(io.LimitReader(res.Body, end-start+1))
	if err == nil && int64(len(body)) != end-start {
		err = io.ErrUnexpectedEOF
	}
	return start, body, err
}

func serveFrom(p []byte, off, start int64, data []byte) (int, bool) {
	if off < start || off >= start+int64(len(data)) || off+int64(len(p)) > start+int64(len(data)) {
		return 0, false
	}
	return copy(p, data[off-start:]), true
}

func (r *remoteRange) ReadAt(p []byte, off int64) (int, error) {
	if n, ok := serveFrom(p, off, r.start, r.data); ok {
		return n, nil
	}
	if n, ok := serveFrom(p, off, r.window.start, r.window.data); ok {
		return n, nil
	}
	size := int64(len(p))
	if size < msixWindowBytes {
		size = msixWindowBytes
	}
	end := off + size - 1
	if end >= r.total {
		end = r.total - 1
	}
	start, data, err := r.fetch(off, end+1)
	if err != nil {
		return 0, err
	}
	r.window.start, r.window.data = start, data
	if off < start || off >= start+int64(len(data)) {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, data[off-start:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// remoteMSIXVersion reads the package identity without downloading the package,
// and applies the install-time identity rules so a foreign package is never
// offered as an update.
func (d *toolDownloader) remoteMSIXVersion(ctx context.Context, raw, agent, arch string) (string, error) {
	return d.remoteMSIXVersionFor(ctx, raw, agent, arch, guiInfo{})
}

func (d *toolDownloader) remoteMSIXVersionFor(ctx context.Context, raw, agent, arch string, current guiInfo) (string, error) {
	if !d.allow(raw) {
		return "", errors.New("download source rejected")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	key := msixProbeKey{raw, agent, arch}
	d.versionMu.Lock()
	previous := d.versions[key]
	d.versionMu.Unlock()
	r := &remoteRange{ctx: ctx, d: d, raw: raw, previous: previous}
	start, tail, err := r.fetch(-msixTailBytes, 0)
	if err != nil {
		return "", err
	}
	identity := previous.identity
	if !r.unchanged {
		// A fresh representation supersedes the old validator even if its
		// replacement has only a weak ETag or fails manifest validation.
		if previous.etag != "" {
			d.versionMu.Lock()
			if saved := d.versions[key]; saved.url == previous.url && saved.etag == previous.etag {
				delete(d.versions, key)
			}
			d.versionMu.Unlock()
		}
		r.start, r.data = start, tail
		z, err := zip.NewReader(r, r.total)
		if err != nil {
			return "", err
		}
		identity, err = readMSIXIdentity(z.File)
		if err != nil {
			return "", err
		}
	}
	if err = checkMSIXIdentity(identity, agent, arch); err != nil {
		return "", err
	}
	if current.PackageName != "" {
		if err = checkAppxChannel(current, identity); err != nil {
			return "", err
		}
	}
	if identity.Version == "" {
		return "", errors.New("桌面版安装包缺少版本信息")
	}
	if !r.unchanged && r.etag != "" && r.finalURL != "" && ctx.Err() == nil {
		d.versionMu.Lock()
		if d.versions == nil || len(d.versions) >= 32 {
			d.versions = make(map[msixProbeKey]msixProbe)
		}
		d.versions[key] = msixProbe{url: r.finalURL, etag: r.etag, identity: identity}
		d.versionMu.Unlock()
	}
	return identity.Version, nil
}

// firstRemoteMSIXVersion tries sources in order: one source being rate limited
// or blocked in this network must not hide an available update.
func (d *toolDownloader) firstRemoteMSIXVersion(ctx context.Context, sources []string, agent, arch string, channel guiInfo) (string, error) {
	var failures []error
	var best string
	for _, raw := range sources {
		// A working but lagging mirror is a fallback. Give the secondary
		// mirror a short chance before checking the original vendor.
		probeCtx := ctx
		var cancel context.CancelFunc
		if best != "" {
			probeCtx, cancel = context.WithTimeout(ctx, 4*time.Second)
		}
		version, err := d.remoteMSIXVersionFor(probeCtx, raw, agent, arch, channel)
		if cancel != nil {
			cancel()
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			if newerVersion(version, channel.Version) {
				return version, nil
			}
			if newerVersion(version, best) {
				best = version
			}
			continue
		}
		failures = append(failures, err)
	}
	if best != "" {
		return best, nil
	}
	return "", errors.Join(failures...)
}
