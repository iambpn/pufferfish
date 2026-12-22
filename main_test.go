package main

import (
	"testing"

	"fyne.io/fyne/v2/test"
	system "golang.design/x/clipboard"

	"github.com/iambpn/pufferfish/internal/clipboard"
)

func TestStorageDirUsesTheAppsRootURI(t *testing.T) {
	a := test.NewTempApp(t)

	dir := storageDir(a)
	if dir == "" {
		t.Fatal("want a non-empty storage dir for a test app with storage")
	}
}

func TestRestoreLastItemWithEmptyStoreDoesNothing(t *testing.T) {
	store := clipboard.NewStore(t.TempDir())
	watcher := clipboard.NewWatcher(store)

	restoreLastItem(store, watcher) // must not panic when there is nothing to restore
}

// restoreIntoClipboardWith puts text on the system clipboard, restores a
// history that has "newest" at the top, and returns the text that is on the
// clipboard then. An empty text empties the clipboard first.
func restoreIntoClipboardWith(t *testing.T, text string) string {
	t.Helper()
	if err := clipboard.Init(); err != nil {
		t.Skipf("system clipboard unavailable: %v", err)
	}
	if _, err := system.Write(t.Context(), system.FmtText, []byte(text)); err != nil {
		t.Fatal(err)
	}

	store := clipboard.NewStore(t.TempDir())
	t.Cleanup(store.Flush)
	store.Add(clipboard.NewTextItem("older"))
	store.Add(clipboard.NewTextItem("newest"))
	restoreLastItem(store, clipboard.NewWatcher(store))

	got, err := system.Read(t.Context(), system.FmtText)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestRestoreLastItemPutsTheNewestItemOnAnEmptyClipboard(t *testing.T) {
	if got := restoreIntoClipboardWith(t, ""); got != "newest" {
		t.Fatalf("got %q on the clipboard, want the newest item", got)
	}
}

func TestRestoreLastItemKeepsTheContentOfTheClipboard(t *testing.T) {
	if got := restoreIntoClipboardWith(t, "copied before the start"); got != "copied before the start" {
		t.Fatalf("got %q on the clipboard, want the content from before the start", got)
	}
}
