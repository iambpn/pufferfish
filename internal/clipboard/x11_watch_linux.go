/*
The X11 watch for clipboard changes.

The XFIXES extension of the X server sends an event each time an application
takes a selection. One event arrives for each copy, also when the content is
equal to the content of the copy before it.
*/
package clipboard

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	"fyne.io/fyne/v2"
	system "golang.design/x/clipboard"
)

const (
	x11OpQueryExtension = 98

	// The first request to XFIXES must state the version that the client
	// supports. Version 1 is the first one with selection events.
	xfixesQueryVersion         = 0
	xfixesSelectSelectionInput = 2
	xfixesMajorVersion         = 1

	// xfixesNewOwnerMask selects the events for a new owner of a selection.
	xfixesNewOwnerMask = 1
)

// errNoXFixes reports that the X server cannot send selection events.
var errNoXFixes = errors.New("clipboard: the X server has no XFIXES extension")

// followX11Changes feeds the copies in the named selection into the store
// until ctx ends, and then returns true. With catchUp it first records the
// content that the selection has at the start. It returns false when the
// library does not use X11, or when the X server cannot report changes, so
// that the caller can watch the clipboard in a different way.
func (w *Watcher) followX11Changes(ctx context.Context, selection string, catchUp bool) bool {
	if !usesX11 {
		return false
	}
	changes, err := openX11Changes(selection)
	if err != nil {
		fyne.LogError("could not watch the X11 clipboard for changes", err)
		return false
	}
	defer changes.close()
	stopClosing := context.AfterFunc(ctx, changes.close)
	defer stopClosing()

	last := w.readX11(selection)
	if catchUp && ctx.Err() == nil {
		w.recordX11(last)
	}
	for {
		err := changes.waitNext()
		if ctx.Err() != nil {
			return true
		}
		if err != nil {
			fyne.LogError("lost the watch of the X11 clipboard", err)
			return false
		}

		content := w.readX11(selection)
		if ctx.Err() != nil {
			return true
		}
		if !content.isReofferOf(last) {
			w.recordX11(content)
		}
		last = content
	}
}

// readX11 reads the content of the named selection that the user wants in the
// history. The result is empty when the owner does not answer.
func (w *Watcher) readX11(selection string) x11Content {
	content, err := readX11Content(selection, w.capturesImages())
	if err != nil {
		fyne.LogError("could not read the X11 clipboard", err)
	}
	return content
}

// recordX11 records content in the store. The text comes last, so it is the
// newest item when an application offers its copy as text and as an image.
func (w *Watcher) recordX11(content x11Content) {
	w.handle(system.Data{Format: system.FmtImage, Bytes: content.image})
	w.handle(system.Data{Format: system.FmtText, Bytes: content.text})
}

// x11Changes reports each new owner of one selection.
type x11Changes struct {
	conn *x11Conn
	// eventCode is the code that the server gave to the selection event.
	eventCode byte
}

// openX11Changes subscribes to the changes of the named selection. The caller
// must close the result.
func openX11Changes(selection string) (*x11Changes, error) {
	conn, err := dialX11()
	if err != nil {
		return nil, err
	}
	eventCode, err := subscribeX11Changes(conn, selection)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &x11Changes{conn: conn, eventCode: eventCode}, nil
}

// subscribeX11Changes asks the server to send conn an event for each new
// owner of the named selection. It returns the code of that event.
func subscribeX11Changes(conn *x11Conn, selection string) (eventCode byte, err error) {
	conn.conn.SetDeadline(time.Now().Add(x11SetupTimeout))
	defer conn.conn.SetDeadline(time.Time{})

	selectionAtom, err := conn.intern(selection)
	if err != nil {
		return 0, err
	}
	extension, err := conn.queryXFixes()
	if err != nil {
		return 0, err
	}
	subscribe := xfixesSelectSelection(extension.opcode, conn.window, selectionAtom)
	seq, err := conn.send(subscribe)
	if err != nil {
		return 0, err
	}
	failed, err := conn.requestFailed(seq)
	if err != nil {
		return 0, err
	}
	if failed {
		return 0, errX11Request
	}
	return extension.firstEvent, nil
}

// waitNext waits until an application takes the selection. It returns an
// error when the connection ends.
func (c *x11Changes) waitNext() error {
	for {
		packet, err := c.conn.nextEvent()
		if err != nil {
			return err
		}
		if packet.EventCode() == c.eventCode {
			return nil
		}
	}
}

// close ends the subscription, and makes a waitNext in progress return. More
// than one call is allowed.
func (c *x11Changes) close() { c.conn.Close() }

// x11Extension holds the numbers that the server gave to an extension.
type x11Extension struct {
	opcode     byte
	firstEvent byte
}

// queryXFixes finds the XFIXES extension and prepares it for use.
func (x *x11Conn) queryXFixes() (x11Extension, error) {
	seq, err := x.send(x11QueryExtension("XFIXES"))
	if err != nil {
		return x11Extension{}, err
	}
	reply, err := x.reply(seq)
	if err != nil {
		return x11Extension{}, err
	}
	present := reply.Raw[8] != 0
	if !present {
		return x11Extension{}, errNoXFixes
	}
	extension := x11Extension{opcode: reply.Raw[9], firstEvent: reply.Raw[10]}

	seq, err = x.send(xfixesVersion(extension.opcode))
	if err != nil {
		return x11Extension{}, err
	}
	_, err = x.reply(seq)
	return extension, err
}

// x11QueryExtension builds a request for the numbers of the named extension.
func x11QueryExtension(name string) []byte {
	const nameStart = 8
	paddedName := (len(name) + 3) / 4 * 4
	request := make([]byte, nameStart+paddedName)
	request[0] = x11OpQueryExtension
	binary.LittleEndian.PutUint16(request[2:], uint16(len(request)/4))
	binary.LittleEndian.PutUint16(request[4:], uint16(len(name)))
	copy(request[nameStart:], name)
	return request
}

// xfixesVersion builds the request that tells the server which version of
// XFIXES this client supports. opcode is the number of the extension.
func xfixesVersion(opcode byte) []byte {
	return xfixesRequest(opcode, xfixesQueryVersion, xfixesMajorVersion, 0)
}

// xfixesSelectSelection builds the request that sends window an event for
// each new owner of selection. opcode is the number of the extension.
func xfixesSelectSelection(opcode byte, window, selection uint32) []byte {
	return xfixesRequest(opcode, xfixesSelectSelectionInput, window, selection, xfixesNewOwnerMask)
}

// xfixesRequest builds a request to XFIXES. opcode is the number of the
// extension, and minor selects one of its requests.
func xfixesRequest(opcode, minor byte, arguments ...uint32) []byte {
	request := []byte{opcode, minor}
	request = binary.LittleEndian.AppendUint16(request, uint16(1+len(arguments)))
	for _, argument := range arguments {
		request = binary.LittleEndian.AppendUint32(request, argument)
	}
	return request
}
