/*
The X11 reader for the content of a selection.

An application that needs the clipboard asks the owner of the selection for
one format, which X11 calls a target. The owner writes the data to a property
of the window that asked, and then sends a SelectionNotify event.

One X11 request holds a limited number of bytes, usually 262140. For larger
data the owner writes a property of the type INCR, and then sends the data in
parts. The reader deletes the property to ask for the next part. An empty part
ends the transfer.
*/
package clipboard

import (
	"bytes"
	"encoding/binary"
	"slices"
	"time"

	x11wire "golang.design/x/x11"
)

// x11ReadTimeout is how long the owner of a selection can take to answer.
const x11ReadTimeout = 5 * time.Second

// x11Content is what a selection held at one moment. A format that the owner
// does not offer is empty.
type x11Content struct {
	// targets are the atoms of the formats that the owner offers.
	targets []uint32
	text    []byte
	image   []byte
}

// readX11Content reads the text of the named selection, and with withImage
// also its image.
func readX11Content(selection string, withImage bool) (x11Content, error) {
	conn, err := dialX11()
	if err != nil {
		return x11Content{}, err
	}
	defer conn.Close()

	reader, err := newX11Reader(conn, selection)
	if err != nil {
		return x11Content{}, err
	}
	return reader.readContent(withImage)
}

// isReofferOf reports whether c is the content of earlier that the desktop
// offers again, and not a new copy. A desktop such as GNOME keeps the content
// when its application closes, and offers it in fewer formats than the
// application did.
func (c x11Content) isReofferOf(earlier x11Content) bool {
	sameContent := bytes.Equal(c.text, earlier.text) && bytes.Equal(c.image, earlier.image)
	if !sameContent {
		return false
	}
	return offersAll(earlier.targets, c.targets) && !offersAll(c.targets, earlier.targets)
}

// offersAll reports whether targets holds each atom of wanted.
func offersAll(targets, wanted []uint32) bool {
	for _, atom := range wanted {
		if !slices.Contains(targets, atom) {
			return false
		}
	}
	return true
}

// x11Reader reads one selection through its own connection.
type x11Reader struct {
	conn      *x11Conn
	selection uint32
	// property receives the data on the window of conn.
	property uint32
	// incr is the type of a property that announces data in parts.
	incr uint32
}

// newX11Reader prepares a reader for the named selection. The caller closes
// conn.
func newX11Reader(conn *x11Conn, selection string) (*x11Reader, error) {
	conn.conn.SetDeadline(time.Now().Add(x11ReadTimeout))

	selectionAtom, err := conn.intern(selection)
	if err != nil {
		return nil, err
	}
	property, err := conn.intern("PUFFERFISH_DATA")
	if err != nil {
		return nil, err
	}
	incr, err := conn.intern("INCR")
	if err != nil {
		return nil, err
	}
	if _, err := conn.send(x11SelectEvents(conn.window, x11PropertyChangeMask)); err != nil {
		return nil, err
	}
	return &x11Reader{conn: conn, selection: selectionAtom, property: property, incr: incr}, nil
}

// readContent reads the list of formats, the text, and with withImage also
// the image.
func (r *x11Reader) readContent(withImage bool) (x11Content, error) {
	targets, err := r.read("TARGETS")
	if err != nil {
		return x11Content{}, err
	}
	text, err := r.read("UTF8_STRING")
	if err != nil {
		return x11Content{}, err
	}
	content := x11Content{targets: x11Atoms(targets), text: text}
	if !withImage {
		return content, nil
	}
	content.image, err = r.read("image/png")
	if err != nil {
		return x11Content{}, err
	}
	return content, nil
}

// read returns the selection in the named target. The result is empty when
// the selection has no owner, or when the owner does not offer the target.
func (r *x11Reader) read(target string) ([]byte, error) {
	r.conn.conn.SetDeadline(time.Now().Add(x11ReadTimeout))

	targetAtom, err := r.conn.intern(target)
	if err != nil {
		return nil, err
	}
	convert := x11wire.ConvertSelection(r.conn.window, r.selection, targetAtom, r.property, x11wire.CurrentTime)
	if _, err := r.conn.send(convert); err != nil {
		return nil, err
	}
	answer, err := r.waitAnswer()
	if err != nil {
		return nil, err
	}
	if answer.Property == x11wire.None {
		return nil, nil
	}
	propertyType, data, err := r.takeProperty()
	if err != nil {
		return nil, err
	}
	if propertyType == r.incr {
		return r.readParts()
	}
	return data, nil
}

// readParts returns the data that the owner sends in parts. The owner has
// x11ReadTimeout for each part.
func (r *x11Reader) readParts() ([]byte, error) {
	var data []byte
	for {
		r.conn.conn.SetDeadline(time.Now().Add(x11ReadTimeout))
		if err := r.waitPart(); err != nil {
			return nil, err
		}
		_, part, err := r.takeProperty()
		if err != nil {
			return nil, err
		}
		if len(part) == 0 {
			return data, nil
		}
		data = append(data, part...)
	}
}

// waitPart waits until the owner writes the next part to the property.
func (r *x11Reader) waitPart() error {
	for {
		packet, err := r.conn.nextEvent()
		if err != nil {
			return err
		}
		if packet.EventCode() != x11EventPropertyNotify {
			continue
		}
		event := x11PropertyNotify(packet)
		if event.Atom == r.property && !event.Deleted {
			return nil
		}
	}
}

// waitAnswer returns the answer of the owner to a request.
func (r *x11Reader) waitAnswer() (x11wire.SelectionNotifyEvent, error) {
	for {
		packet, err := r.conn.nextEvent()
		if err != nil {
			return x11wire.SelectionNotifyEvent{}, err
		}
		if packet.EventCode() == x11wire.EventSelectionNotify {
			return packet.SelectionNotify(), nil
		}
	}
}

// takeProperty returns the type and the data of the property, and deletes the
// property.
func (r *x11Reader) takeProperty() (propertyType uint32, data []byte, err error) {
	request := x11wire.GetProperty(true, r.conn.window, r.property, 0, 0, x11WholeProperty)
	seq, err := r.conn.send(request)
	if err != nil {
		return 0, nil, err
	}
	reply, err := r.conn.reply(seq)
	if err != nil {
		return 0, nil, err
	}
	propertyType = binary.LittleEndian.Uint32(reply.Raw[8:])
	return propertyType, reply.PropertyValue(), nil
}

// x11WholeProperty is the length that makes GetProperty return all data.
const x11WholeProperty = 0xffffffff

// x11Atoms decodes a list of atoms.
func x11Atoms(data []byte) []uint32 {
	atoms := make([]uint32, 0, len(data)/4)
	for len(data) >= 4 {
		atoms = append(atoms, binary.LittleEndian.Uint32(data))
		data = data[4:]
	}
	return atoms
}
