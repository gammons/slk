//go:build goolm && sqlite_fts5

package matrix

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/attachment"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ids"
	"github.com/gammons/slk/internal/text"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/searchresults"
)

// searchChannel runs a local full-text search over the room's (decrypted)
// messages. Encrypted rooms can't be searched server-side, so local is
// the only option that covers them.
func (b *Backend) searchChannel(channelID ids.ChannelID, query string) core.Msg {
	ctx := b.ctx()
	roomID := id.RoomID(channelID)
	terms := strings.Fields(query)
	folded := make([]string, 0, len(terms))
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		folded = append(folded, text.Fold(t))
		// Quote each term so FTS5 operators in user input are literal.
		quoted = append(quoted, `"`+strings.ReplaceAll(t, `"`, `""`)+`"*`)
	}
	resp, err := b.cli.SearchLocal(ctx, &jsoncmd.SearchParams{
		SearchTerm: strings.Join(quoted, " "),
		RoomIDs:    []id.RoomID{roomID},
		Limit:      200,
		SortByTime: true,
	})
	msg := ui.ChannelSearchResultsMsg{ChannelID: string(channelID), Query: query, Terms: folded, Err: err}
	if err != nil {
		return msg
	}
	for _, evt := range resp.Events {
		if isTimelineMessage(evt) && threadRoot(evt) == "" {
			msg.TSes = append(msg.TSes, b.idx.put(evt))
		}
	}
	return msg
}

func searchPreviewText(evt *database.Event) string {
	content := parseMessage(evt)
	if content == nil {
		return ""
	}
	if content.NewContent != nil {
		content = content.NewContent
	}
	content.RemoveReplyFallback()
	if content.MsgType == event.MsgEmote {
		return content.Body
	}
	if content.FileName != "" && content.Body == content.FileName {
		return content.FileName
	}
	return content.Body
}

type matrixWorkspaceSearchQuery struct {
	terms      []string
	roomFilter string
}

func parseMatrixWorkspaceSearch(query string) (matrixWorkspaceSearchQuery, error) {
	var out matrixWorkspaceSearchQuery
	for _, t := range strings.Fields(query) {
		lower := strings.ToLower(t)
		if strings.HasPrefix(lower, "in:") {
			out.roomFilter = strings.TrimPrefix(t[3:], "#")
			continue
		}
		switch {
		case strings.HasPrefix(lower, "from:"), strings.HasPrefix(lower, "to:"), strings.HasPrefix(lower, "with:"),
			strings.HasPrefix(lower, "before:"), strings.HasPrefix(lower, "after:"), strings.HasPrefix(lower, "on:"),
			strings.HasPrefix(lower, "during:"), strings.HasPrefix(lower, "has:"), strings.HasPrefix(lower, "is:"):
			return out, fmt.Errorf("unsupported search filter %q", t)
		default:
			out.terms = append(out.terms, t)
		}
	}
	if len(out.terms) == 0 {
		return out, fmt.Errorf("search query is empty")
	}
	return out, nil
}

func matrixSearchTermQuery(terms []string) string {
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		quoted = append(quoted, `"`+strings.ReplaceAll(t, `"`, `""`)+`"*`)
	}
	return strings.Join(quoted, " ")
}

func (b *Backend) searchWorkspace(query string) core.Msg {
	ctx := b.ctx()
	msg := ui.WorkspaceSearchResultsMsg{Query: query}

	parsed, err := parseMatrixWorkspaceSearch(query)
	if err != nil {
		msg.Err = err
		return msg
	}

	ws := b.activeWorkspace()
	roomIDs := b.workspaceRoomIDs(ws)
	if len(roomIDs) == 0 {
		return msg
	}
	if parsed.roomFilter != "" {
		want := text.Fold(strings.TrimSpace(parsed.roomFilter))
		filtered := roomIDs[:0]
		for _, roomID := range roomIDs {
			r := b.room(roomID)
			if r == nil {
				continue
			}
			name := roomName(r)
			if text.Fold(name) == want || text.Fold(string(roomID)) == want || strings.EqualFold(string(roomID), parsed.roomFilter) {
				filtered = append(filtered, roomID)
			}
		}
		roomIDs = filtered
		if len(roomIDs) == 0 {
			msg.Err = fmt.Errorf("no room matches %q in this workspace", parsed.roomFilter)
			return msg
		}
	}

	const limit = 50
	resp, err := b.cli.SearchLocal(ctx, &jsoncmd.SearchParams{
		SearchTerm: matrixSearchTermQuery(parsed.terms),
		RoomIDs:    roomIDs,
		Limit:      limit + 1,
		SortByTime: true,
	})
	if err != nil {
		msg.Err = err
		return msg
	}
	for _, evt := range resp.Events {
		if !isTimelineMessage(evt) {
			continue
		}
		if len(msg.Items) >= limit {
			msg.Truncated = true
			break
		}
		roomID := evt.RoomID
		name := string(roomID)
		isDM := false
		if room := b.room(roomID); room != nil {
			if room.Name != nil {
				name = *room.Name
			}
			if room.DMUserID != nil {
				isDM = true
				if name == "" || name == string(roomID) {
					name = b.displayName(*room.DMUserID)
				}
			}
			if name == "" {
				name = string(roomID)
			}
		}
		clock, date := formatTime(evt.Timestamp.Time, b.TimestampFormat)
		item := searchresults.Item{
			ChannelID:   string(roomID),
			ChannelName: name,
			UserName:    b.displayName(evt.Sender),
			TS:          b.idx.put(evt),
			Text:        searchPreviewText(evt),
			Timestamp:   clock + " " + date,
			IsDM:        isDM,
		}
		if root := threadRoot(evt); root != "" {
			if rootTS, ok := b.tsForEvent(ctx, roomID, root); ok {
				item.ThreadTS = rootTS
			}
		}
		msg.Items = append(msg.Items, item)
	}
	if !msg.Truncated {
		msg.Total = len(msg.Items)
	}
	return msg
}

func (b *Backend) workspaceRoomIDs(ws string) []id.RoomID {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []id.RoomID
	for roomID, r := range b.rooms {
		if _, ok := b.channelItemLocked(r); !ok {
			continue
		}
		if b.inWorkspaceLocked(roomID, ws) {
			ids = append(ids, roomID)
		}
	}
	return ids
}

// upload sends each attachment as its own file message, encrypting it
// first when the room is encrypted. A caption follows as a text message.
func (b *Backend) upload(channelID, threadTS, caption string, attachments []core.PendingAttachment) core.Cmd {
	return func() core.Msg {
		ctx := b.ctx()
		roomID := id.RoomID(channelID)
		room := b.room(roomID)
		if room == nil {
			return ui.UploadResultMsg{Err: errors.New("unknown room")}
		}
		var rel *event.RelatesTo
		if threadTS != "" {
			root, replies, err := b.threadEvents(ctx, roomID, threadTS)
			if err != nil {
				return ui.UploadResultMsg{Err: err}
			}
			latest := root.ID
			if n := len(replies); n > 0 {
				latest = replies[n-1].ID
			}
			rel = (&event.RelatesTo{}).SetThread(root.ID, latest)
		}
		for i, att := range attachments {
			b.emit(ui.UploadProgressMsg{Done: i, Total: len(attachments)})
			data := att.Bytes
			if data == nil {
				var err error
				data, err = os.ReadFile(att.Path)
				if err != nil {
					return ui.UploadResultMsg{Err: fmt.Errorf("reading %s: %w", att.Filename, err)}
				}
			}
			if err := b.sendFile(ctx, room, att.Filename, att.Mime, data, rel); err != nil {
				return ui.UploadResultMsg{Err: fmt.Errorf("uploading %s: %w", att.Filename, err)}
			}
		}
		if strings.TrimSpace(caption) != "" {
			body, mentions := b.prepareText(caption)
			if _, err := b.cli.SendMessage(ctx, roomID, nil, nil, body, rel, mentions, nil); err != nil {
				return ui.UploadResultMsg{Err: err}
			}
		}
		b.emit(ui.UploadProgressMsg{Done: len(attachments), Total: len(attachments)})
		return ui.UploadResultMsg{}
	}
}

func (b *Backend) sendFile(ctx context.Context, room *database.Room, name, mimeType string, data []byte, rel *event.RelatesTo) error {
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(name))
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	content := &event.MessageEventContent{
		MsgType:  event.MsgFile,
		Body:     name,
		FileName: name,
		Info:     &event.FileInfo{MimeType: mimeType, Size: len(data)},
	}
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		content.MsgType = event.MsgImage
	case strings.HasPrefix(mimeType, "video/"):
		content.MsgType = event.MsgVideo
	case strings.HasPrefix(mimeType, "audio/"):
		content.MsgType = event.MsgAudio
	}
	uploadMime := mimeType
	var file *attachment.EncryptedFile
	if room.EncryptionEvent != nil {
		file = attachment.NewEncryptedFile()
		// Encrypt a copy: data is the composer's attachment, which a
		// retry after a failed upload sends again.
		data = bytes.Clone(data)
		file.EncryptInPlace(data)
		uploadMime = "application/octet-stream"
	}
	resp, err := b.cli.Client.UploadBytes(ctx, data, uploadMime)
	if err != nil {
		return err
	}
	if file != nil {
		content.File = &event.EncryptedFileInfo{EncryptedFile: *file, URL: resp.ContentURI.CUString()}
	} else {
		content.URL = resp.ContentURI.CUString()
	}
	content.RelatesTo = rel
	_, err = b.cli.Send(ctx, room.ID, event.EventMessage, content, false, true)
	return err
}

// download fetches (and decrypts) the media of the event ref points at
// into the download directory, returning the saved path.
func (b *Backend) download(ctx context.Context, ref, name string) (string, error) {
	roomID, evtID, ok := parseEventRef(ref)
	if !ok {
		return "", fmt.Errorf("not a Matrix attachment: %s", ref)
	}
	evt, err := b.cli.DB.Event.GetByID(ctx, roomID, evtID)
	if err != nil || evt == nil {
		return "", fmt.Errorf("attachment event not found")
	}
	content := parseMessage(evt)
	if content == nil {
		return "", fmt.Errorf("unreadable attachment event")
	}
	data, _, err := b.downloadMedia(ctx, content, false)
	if err != nil {
		return "", err
	}
	dir := b.DownloadDir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := uniquePath(filepath.Join(dir, filepath.Base(name)))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// AvatarURL returns the URL of userID's avatar for FetchImage, or ""
// when the user has none.
func (b *Backend) AvatarURL(userID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.avatars[id.UserID(userID)])
}

// avatarThumbPx is the server-side thumbnail size fetched for avatars:
// about twice the 4x2-cell slot at a typical cell size.
const avatarThumbPx = 64

// FetchImage downloads (and decrypts) the image a media ref from
// imageThumbs names, or a thumbnail of an avatar URL from AvatarURL,
// returning its bytes and MIME type. It is the image fetcher's
// downloader.
func (b *Backend) FetchImage(ctx context.Context, ref string) ([]byte, string, error) {
	if strings.HasPrefix(ref, "mxc://") {
		return b.downloadThumbnail(ctx, id.ContentURIString(ref))
	}
	roomID, evtID, thumb, ok := parseMediaRef(ref)
	if !ok {
		return nil, "", fmt.Errorf("not a Matrix image: %s", ref)
	}
	evt, err := b.cli.DB.Event.GetByID(ctx, roomID, evtID)
	if err != nil || evt == nil {
		return nil, "", fmt.Errorf("image event not found")
	}
	content := parseMessage(evt)
	if content == nil {
		return nil, "", fmt.Errorf("unreadable image event")
	}
	return b.downloadMedia(ctx, content, thumb)
}

// downloadMedia fetches the media of a message, or its thumbnail, and
// decrypts it if it is encrypted.
func (b *Backend) downloadMedia(ctx context.Context, content *event.MessageEventContent, thumb bool) ([]byte, string, error) {
	mxc, file, mimeType := mediaSource(content, thumb)
	uri, err := mxc.Parse()
	if err != nil {
		return nil, "", fmt.Errorf("bad media URL: %w", err)
	}
	data, err := b.cli.Client.DownloadBytes(ctx, uri)
	if err != nil {
		return nil, "", err
	}
	if file != nil {
		if err := file.DecryptInPlace(data); err != nil {
			return nil, "", fmt.Errorf("decrypting: %w", err)
		}
	}
	return data, mimeType, nil
}

// mediaSource picks where a message's media (or, with thumb, its
// thumbnail) lives: its mxc URL, the decryption info when encrypted,
// and the MIME type the event states. A thumbnail the event lacks falls
// back to the full media.
func mediaSource(content *event.MessageEventContent, thumb bool) (id.ContentURIString, *event.EncryptedFileInfo, string) {
	info := content.Info
	if thumb && info != nil && (info.ThumbnailFile != nil || info.ThumbnailURL != "") {
		var mimeType string
		if info.ThumbnailInfo != nil {
			mimeType = info.ThumbnailInfo.MimeType
		}
		if f := info.ThumbnailFile; f != nil {
			return f.URL, f, mimeType
		}
		return info.ThumbnailURL, nil, mimeType
	}
	var mimeType string
	if info != nil {
		mimeType = info.MimeType
	}
	if f := content.File; f != nil {
		return f.URL, f, mimeType
	}
	return content.URL, nil, mimeType
}

// uniquePath appends " (n)" before the extension until path is unused.
func uniquePath(path string) string {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for n := 1; ; n++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, n, ext)
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
}

// downloadThumbnail fetches a cropped square thumbnail of unencrypted
// media, such as an avatar.
func (b *Backend) downloadThumbnail(ctx context.Context, mxc id.ContentURIString) ([]byte, string, error) {
	uri, err := mxc.Parse()
	if err != nil {
		return nil, "", fmt.Errorf("bad media URL: %w", err)
	}
	resp, err := b.cli.Client.DownloadThumbnail(ctx, uri, avatarThumbPx, avatarThumbPx,
		mautrix.DownloadThumbnailExtra{Method: "crop"})
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}
