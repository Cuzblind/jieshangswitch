package clientruntime

// Keep only the final 16 KiB of installer output for diagnostics.
type tailBuffer struct{ b []byte }

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.b = append(b.b, p...)
	if len(b.b) > 16384 {
		b.b = b.b[len(b.b)-16384:]
	}
	return n, nil
}
