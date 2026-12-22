//go:build !linux

package clipboard

import (
	"context"

	system "golang.design/x/clipboard"
)

// initBackend does nothing, because the library has one backend here.
func initBackend() {}

// writeImage places png on the system clipboard. The returned channel
// closes when another writer replaces the image.
func writeImage(png []byte) (<-chan struct{}, error) {
	return system.Write(context.Background(), system.FmtImage, png)
}
