//go:build goolm && sqlite_fts5

package matrix

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/ui"
)

// changedMsgs is every NewMessageMsg f has emitted.
func changedMsgs(f *deliveryFixture) []ui.NewMessageMsg {
	var out []ui.NewMessageMsg
	for _, m := range f.msgs() {
		if nm, ok := m.(ui.NewMessageMsg); ok {
			out = append(out, nm)
		}
	}
	return out
}

// An edit replaces the row on screen: the TUI applies a NewMessageMsg to
// a message it already shows only when Changed is set (reduceNewMessage);
// without it the edit is dropped as a duplicate TS.
func TestEmitEdit_IsAChange(t *testing.T) {
	f := newDeliveryFixture(t)
	orig := f.text("$orig", dlvMe, 1000)
	edit := f.event("$edit", dlvMe, event.EventMessage, nil, 2000, map[string]any{
		"msgtype":       "m.text",
		"body":          "* fixed",
		"m.new_content": map[string]any{"msgtype": "m.text", "body": "fixed"},
		"m.relates_to":  map[string]any{"rel_type": "m.replace", "event_id": orig.ID},
	})
	f.b.emitEdit(f.ctx, dlvRoom, edit)
	got := changedMsgs(f)
	if len(got) != 1 {
		t.Fatalf("got %d NewMessageMsgs, want 1", len(got))
	}
	m := got[0]
	if !m.Changed || !m.Message.IsEdited || !strings.Contains(m.Message.Text, "fixed") {
		t.Errorf("got Changed=%v IsEdited=%v Text=%q; want a changed, edited row reading \"fixed\"",
			m.Changed, m.Message.IsEdited, m.Message.Text)
	}
	if m.Message.TS != makeTS(orig) {
		t.Errorf("TS = %q, want the original's %q", m.Message.TS, makeTS(orig))
	}
}

// A message decrypted after its placeholder was drawn replaces the
// placeholder in place (Changed), and is not marked "(edited)": nobody
// edited it.
func TestHandleDecrypted_ReplacesPlaceholder(t *testing.T) {
	f := newDeliveryFixture(t)
	evt := f.text("$late", id.UserID("@them:example.com"), 1000)
	f.b.handleDecrypted(&jsoncmd.EventsDecrypted{RoomID: dlvRoom, Events: []*database.Event{evt}})
	got := changedMsgs(f)
	if len(got) != 1 {
		t.Fatalf("got %d NewMessageMsgs, want 1", len(got))
	}
	if !got[0].Changed || got[0].Message.IsEdited {
		t.Errorf("got Changed=%v IsEdited=%v; want Changed and not edited", got[0].Changed, got[0].Message.IsEdited)
	}
}

// sendFile must not encrypt the caller's bytes in place: they are the
// composer's pending attachment, and a retry after a failed upload would
// otherwise send ciphertext of ciphertext.
func TestSendFile_KeepsCallerBytes(t *testing.T) {
	f := newDeliveryFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"errcode":"M_UNKNOWN"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	cli, err := mautrix.NewClient(srv.URL, dlvMe, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.DefaultHTTPRetries = 0
	f.b.cli.Client = cli
	room := &database.Room{ID: dlvRoom, EncryptionEvent: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}}
	data := []byte("the original image bytes")
	want := bytes.Clone(data)
	if err := f.b.sendFile(f.ctx, room, "a.png", "image/png", data, nil); err == nil {
		t.Fatal("upload to a failing server succeeded")
	}
	if !bytes.Equal(data, want) {
		t.Errorf("caller's bytes changed to %q", data)
	}
}

// An edit of an image's caption keeps the image: the change replaces the
// shown attachments, so it must carry the original's.
func TestEmitEdit_KeepsAttachments(t *testing.T) {
	f := newDeliveryFixture(t)
	orig := f.event("$img", dlvMe, event.EventMessage, nil, 1000, map[string]any{
		"msgtype": "m.image", "body": "cat.png", "url": "mxc://example.com/cat",
		"info": map[string]any{"mimetype": "image/png", "w": 360, "h": 240, "size": 1000},
	})
	edit := f.event("$imgedit", dlvMe, event.EventMessage, nil, 2000, map[string]any{
		"msgtype":       "m.image",
		"body":          "* a cat",
		"m.new_content": map[string]any{"msgtype": "m.image", "body": "a cat", "url": "mxc://example.com/cat"},
		"m.relates_to":  map[string]any{"rel_type": "m.replace", "event_id": orig.ID},
	})
	f.b.emitEdit(f.ctx, dlvRoom, edit)
	got := changedMsgs(f)
	if len(got) != 1 {
		t.Fatalf("got %d NewMessageMsgs, want 1", len(got))
	}
	if len(got[0].Message.Attachments) == 0 {
		t.Errorf("edit dropped the image: %+v", got[0].Message)
	}
}
