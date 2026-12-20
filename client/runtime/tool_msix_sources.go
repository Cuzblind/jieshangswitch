package clientruntime

import (
	"context"
	"io"
	"net/http"
	"time"
)

// Race only tiny samples, never full packages or deployments. A relay that's
// slow to resolve its temporary Store URL shouldn't block a healthy HTTPS
// mirror. Failure to support Range does not disqualify a source as a backup.
const msixProbeBytes = 64 << 10

func (d *toolDownloader) sampleMSIX(ctx context.Context, rel guiRelease) bool {
	if !d.allow(rel.URL) {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.URL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=0-65535")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "JieshangAI-Installer/0.2")
	res, err := d.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return false
	}
	var magic [4]byte
	if _, err = io.ReadFull(res.Body, magic[:]); err != nil || string(magic[:]) != "PK\x03\x04" {
		return false
	}
	_, err = io.CopyN(io.Discard, res.Body, msixProbeBytes-4)
	return err == nil
}

func preferResponsiveMSIX(ctx context.Context, target string, sources []winGUICandidate) []winGUICandidate {
	if len(sources) < 2 || ctx.Err() != nil {
		return sources
	}
	type result struct {
		index int
		rel   guiRelease
		ok    bool
	}
	probe, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ready := make(chan result, len(sources))
	for i, c := range sources {
		go func() {
			res := result{index: i}
			if c.Sample != nil {
				file, rel, ok, err := c.Resolve(probe)
				if err == nil && ok && file == "" && (rel.Version == "" || versionMeetsTarget(rel.Version, target)) {
					res.rel, res.ok = rel, c.Sample(probe, rel)
				}
			}
			ready <- res
		}()
	}
	for range sources {
		select {
		case <-probe.Done():
			return sources
		case r := <-ready:
			if !r.ok {
				continue
			}
			first := sources[r.index]
			first.Resolve = func(context.Context) (string, guiRelease, bool, error) {
				return "", r.rel, true, nil
			}
			ordered := []winGUICandidate{first}
			ordered = append(ordered, sources[:r.index]...)
			return append(ordered, sources[r.index+1:]...)
		}
	}
	return sources
}
