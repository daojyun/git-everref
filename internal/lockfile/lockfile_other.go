//go:build !unix

package lockfile

// WithLock is a no-op on platforms without flock; per-repository
// serialisation there arrives with the platform port (design §8.2).
func WithLock(path string, fn func() error) error {
	return fn()
}
