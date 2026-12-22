//go:build !linux

package clipboard

import "context"

// followX11Changes reports false, because only the Linux build has X11 code.
func (w *Watcher) followX11Changes(ctx context.Context, selection string, catchUp bool) bool {
	return false
}
