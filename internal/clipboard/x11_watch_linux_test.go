package clipboard

import (
	"bytes"
	"context"
	"image/color"
	"maps"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	x11wire "golang.design/x/x11"
)

// x11TestCopy is what an application offers when it copies: the data for each
// target.
type x11TestCopy map[string][]byte

// textCopy returns the copy of an application that offers text in two
// formats.
func textCopy(text string) x11TestCopy {
	return x11TestCopy{"UTF8_STRING": []byte(text), "STRING": []byte(text)}
}

// copyToTestSelection takes the test selection and serves content until a
// different owner takes it, as an application does after a copy.
func copyToTestSelection(t *testing.T, content x11TestCopy) {
	t.Helper()
	conn, err := dialX11()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	selection, err := conn.intern(x11TestSelection)
	if err != nil {
		t.Fatal(err)
	}
	served := map[uint32][]byte{}
	for target, data := range content {
		atom, err := conn.intern(target)
		if err != nil {
			t.Fatal(err)
		}
		served[atom] = data
	}
	targets, err := conn.intern("TARGETS")
	if err != nil {
		t.Fatal(err)
	}
	served[targets] = x11wire.AtomList(slices.Collect(maps.Keys(served))...)

	if _, err := conn.send(x11wire.SetSelectionOwner(conn.window, selection, x11wire.CurrentTime)); err != nil {
		t.Fatal(err)
	}
	if err := conn.flush(); err != nil {
		t.Fatal(err)
	}
	go serveTestCopy(conn, served)
}

// serveTestCopy answers the requests on conn with the data in served, until
// the owner loses the selection.
func serveTestCopy(conn *x11Conn, served map[uint32][]byte) {
	defer conn.Close()
	for {
		packet, err := conn.nextEvent()
		if err != nil || packet.EventCode() == x11wire.EventSelectionClear {
			return
		}
		if packet.EventCode() != x11wire.EventSelectionRequest {
			continue
		}
		request := packet.SelectionRequest()
		notify := x11wire.SelectionNotify{
			Time:      request.Time,
			Requestor: request.Requestor,
			Selection: request.Selection,
			Target:    request.Target,
		}
		if data, ok := served[request.Target]; ok {
			notify.Property = request.Property
			conn.send(x11wire.ChangeProperty(request.Requestor, request.Property, request.Target, 8, data))
		}
		conn.send(x11wire.SendSelectionNotify(notify))
	}
}

// useX11Backend makes the watcher act as if the library uses X11. It skips
// the test when there is no X server.
func useX11Backend(t *testing.T) {
	t.Helper()
	conn, err := dialX11()
	if err != nil {
		t.Skipf("X server unavailable: %v", err)
	}
	conn.Close()

	before := usesX11
	usesX11 = true
	t.Cleanup(func() { usesX11 = before })
}

// watchTestSelection starts a watch of the test selection that also records
// images, and returns the store that it feeds.
func watchTestSelection(t *testing.T, catchUp bool) *Store {
	t.Helper()
	test.NewTempApp(t)
	store := NewStore(t.TempDir())
	t.Cleanup(store.Flush)
	w := NewWatcher(store)
	w.SetCaptureImages(true)

	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan bool)
	go func() { ended <- w.followX11Changes(ctx, x11TestSelection, catchUp) }()
	t.Cleanup(func() {
		cancel()
		if !<-ended {
			t.Error("want followX11Changes to report that it watched the selection")
		}
	})
	time.Sleep(x11TestPause)
	return store
}

// x11TestPause is long enough for the watch to record a copy.
const x11TestPause = 200 * time.Millisecond

// previews returns the text that the history shows for each item in store.
func previews(store *Store) []string {
	var shown []string
	for _, item := range store.Items() {
		shown = append(shown, item.Preview())
	}
	return shown
}

// wantPreviews fails the test when store does not show the wanted items,
// newest first.
func wantPreviews(t *testing.T, store *Store, want ...string) {
	t.Helper()
	if got := previews(store); !slices.Equal(got, want) {
		t.Fatalf("got history %q, want %q", got, want)
	}
}

func TestX11WatchRecordsTheSameTextAgainAfterItWasDeleted(t *testing.T) {
	useX11Backend(t)
	store := watchTestSelection(t, false)
	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)
	wantPreviews(t, store, "A")
	store.RemoveAt(0)

	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)

	wantPreviews(t, store, "A")
}

func TestX11WatchRecordsEachOfSeveralFastCopies(t *testing.T) {
	useX11Backend(t)
	store := watchTestSelection(t, false)

	for _, text := range []string{"A", "B", "C", "D", "E"} {
		copyToTestSelection(t, textCopy(text))
		time.Sleep(x11TestPause / 2)
	}
	time.Sleep(x11TestPause)

	wantPreviews(t, store, "E", "D", "C", "B", "A")
}

func TestX11WatchMovesARepeatedTextAboveAnImage(t *testing.T) {
	useX11Backend(t)
	store := watchTestSelection(t, false)

	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)
	copyToTestSelection(t, x11TestCopy{"image/png": pngBytes(t, 3, 3, color.White)})
	time.Sleep(x11TestPause)
	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)

	wantPreviews(t, store, "A", "Image 3 × 3")
}

// The desktop offers the content of a closed application in fewer formats.
func TestX11WatchKeepsADeletedItemDeletedWhenItsApplicationCloses(t *testing.T) {
	useX11Backend(t)
	store := watchTestSelection(t, false)
	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)
	store.RemoveAt(0)

	reoffer := x11TestCopy{"UTF8_STRING": []byte("A")}
	copyToTestSelection(t, reoffer)
	time.Sleep(x11TestPause)
	wantPreviews(t, store)

	copyToTestSelection(t, textCopy("A"))
	time.Sleep(x11TestPause)
	wantPreviews(t, store, "A")
}

func TestX11WatchRecordsTheContentAtTheStartOnlyWithCatchUp(t *testing.T) {
	useX11Backend(t)
	copyToTestSelection(t, textCopy("A"))

	wantPreviews(t, watchTestSelection(t, false))
	wantPreviews(t, watchTestSelection(t, true), "A")
}

func TestX11WatchLeavesOtherBackendsToTheLibrary(t *testing.T) {
	useX11Backend(t)
	usesX11 = false
	w := NewWatcher(NewStore(t.TempDir()))

	if w.followX11Changes(context.Background(), x11TestSelection, false) {
		t.Fatal("want false when the library does not use X11")
	}
}

func TestX11WatchReportsAMissingXServer(t *testing.T) {
	useX11Backend(t)
	t.Setenv("DISPLAY", "")
	w := NewWatcher(NewStore(t.TempDir()))

	if w.followX11Changes(context.Background(), x11TestSelection, false) {
		t.Fatal("want false without an X server")
	}
}

func TestReadX11ContentIsEmptyWithoutAnOwner(t *testing.T) {
	useX11Backend(t)

	content, err := readX11Content("PUFFERFISH_TEST_WITHOUT_OWNER", true)
	if err != nil {
		t.Fatalf("readX11Content failed: %v", err)
	}
	if len(content.targets)+len(content.text)+len(content.image) != 0 {
		t.Fatalf("want empty content, got %+v", content)
	}
}

func TestReadX11ContentReadsImagesOfEachSize(t *testing.T) {
	useX11Backend(t)
	partSize := newX11TestReader(t).conn.maxPropertyData()

	cases := []struct {
		name string
		size int
	}{
		{"small image in one request", 1000},
		{"largest image for one request", partSize},
		{"one byte above the limit", partSize + 1},
		{"exactly two full parts", 2 * partSize},
		{"large image", 5*partSize + 12345},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			image := randomBytes(t, tc.size)
			if _, err := serveX11Image(x11TestSelection, image); err != nil {
				t.Fatalf("serveX11Image failed: %v", err)
			}

			content, err := readX11Content(x11TestSelection, true)
			if err != nil {
				t.Fatalf("readX11Content failed: %v", err)
			}
			if !bytes.Equal(content.image, image) {
				t.Fatalf("got %d bytes that differ from the %d bytes served", len(content.image), len(image))
			}
		})
	}
}

func TestX11WatchRecordsALargeImage(t *testing.T) {
	useX11Backend(t)
	store := watchTestSelection(t, false)

	if _, err := serveX11Image(x11TestSelection, noisePNG(t, 700, 700)); err != nil {
		t.Fatalf("serveX11Image failed: %v", err)
	}

	waitUntil(t, func() bool { return slices.Equal(previews(store), []string{"Image 700 × 700"}) })
}

func TestIsReofferOfNeedsTheSameContentInFewerFormats(t *testing.T) {
	earlier := x11Content{targets: []uint32{1, 2, 3}, text: []byte("A")}
	cases := []struct {
		name    string
		content x11Content
		want    bool
	}{
		{"same content in fewer formats", x11Content{targets: []uint32{1, 3}, text: []byte("A")}, true},
		{"same content in the same formats", x11Content{targets: []uint32{3, 2, 1}, text: []byte("A")}, false},
		{"same content in other formats", x11Content{targets: []uint32{1, 4}, text: []byte("A")}, false},
		{"other content in fewer formats", x11Content{targets: []uint32{1, 3}, text: []byte("B")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.content.isReofferOf(earlier); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestX11QueryExtensionBuildsTheRequest(t *testing.T) {
	want := []byte{
		98, 0, 4, 0, // opcode, unused byte, length in 4-byte units
		6, 0, 0, 0, // length of the name, unused bytes
		'X', 'F', 'I', 'X', 'E', 'S', 0, 0, // name with padding
	}
	if got := x11QueryExtension("XFIXES"); !bytes.Equal(got, want) {
		t.Fatalf("got % x, want % x", got, want)
	}
}

func TestXFixesSelectSelectionBuildsTheRequest(t *testing.T) {
	want := []byte{
		138, 2, 4, 0, // extension opcode, minor opcode, length in 4-byte units
		0x04, 0x03, 0x02, 0x01, // window
		0x2a, 0, 0, 0, // selection
		1, 0, 0, 0, // event mask: new owner
	}
	if got := xfixesSelectSelection(138, 0x01020304, 42); !bytes.Equal(got, want) {
		t.Fatalf("got % x, want % x", got, want)
	}
}
