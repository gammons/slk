package ui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
)

const (
	pendingEarlierTS = "1700000000.000100"
	pendingRealTS    = "1700000050.000200"
)

// pendingParentApp has one message in C1 and a top-level send whose
// answer has not landed, so the send's placeholder is the last row.
func pendingParentApp(t *testing.T) (*App, string) {
	t.Helper()
	a := newTestApp(t, withActiveChannel("C1"), withActiveTeam("T1"),
		withMessages(messages.MessageItem{TS: pendingEarlierTS, UserID: "U2", UserName: "alice", Text: "earlier"}))
	a.Update(SendMessageMsg{ChannelID: "C1", Text: "PR: https://example.com/pull/1"})
	msgs := a.messagepane.Messages()
	return a, msgs[len(msgs)-1].TS
}

func sentAnswer(localTS string) MessageSentMsg {
	return MessageSentMsg{ChannelID: "C1", LocalTS: localTS, Message: messages.MessageItem{
		TS: pendingRealTS, UserID: "USELF", UserName: "you", Text: "PR: <https://example.com/pull/1>",
	}}
}

// A thread opened on a message still sending is keyed by the
// placeholder's local ts. Once Slack answers, replies must go to the real
// ts, and what was typed before the answer stays in the composer.
func TestThreadOpenedOnPendingSendTakesTheRealTS(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(len(a.messagepane.Messages()) - 1)
	a.openThreadForSelectedMessage()
	if !a.threadVisible || a.threadPanel.ThreadTS() != localTS {
		t.Fatalf("setup: threadVisible=%v ts=%q, want the thread open on %q", a.threadVisible, a.threadPanel.ThreadTS(), localTS)
	}
	a.Update(keyPress('i'))
	typeInsert(a, "con")

	a.Update(sentAnswer(localTS))

	if got := a.threadPanel.ThreadTS(); got != pendingRealTS {
		t.Errorf("thread ts = %q, want %q", got, pendingRealTS)
	}
	if got := a.threadPanel.ParentMsg().TS; got != pendingRealTS {
		t.Errorf("parent ts = %q, want %q", got, pendingRealTS)
	}
	typeInsert(a, "text")
	_, enter := a.Update(keyCode(tea.KeyEnter))
	replies := deliveredMsgs[SendThreadReplyMsg](t, enter)
	want := SendThreadReplyMsg{ChannelID: "C1", ThreadTS: pendingRealTS, Text: "context"}
	if len(replies) != 1 || replies[0] != want {
		t.Fatalf("reply = %+v, want %+v", replies, want)
	}
}

// The composer's draft slot follows the thread to the real ts, so draft
// sync saves it under a ts Slack knows.
func TestThreadComposerSlotTakesTheRealTS(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(len(a.messagepane.Messages()) - 1)
	a.openThreadForSelectedMessage()
	a.threadCompose.SetValue("draft")

	a.Update(sentAnswer(localTS))

	slots := a.threadCompose.Slots()
	if len(slots) != 1 || slots[0].ThreadTS != pendingRealTS || slots[0].Text != "draft" || !slots[0].Visible {
		t.Errorf("thread composer slots = %+v, want the visible draft under %q", slots, pendingRealTS)
	}
}

// A reply sent before the answer went out with the local ts and fails.
// Its failure no longer matches the re-keyed panel, so the re-key must
// not keep its placeholder.
func TestReplySentBeforeTheAnswerLeavesNoPlaceholder(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(len(a.messagepane.Messages()) - 1)
	a.openThreadForSelectedMessage()
	a.Update(SendThreadReplyMsg{ChannelID: "C1", ThreadTS: localTS, Text: "early"})
	if a.threadPanel.ReplyCount() != 1 {
		t.Fatalf("setup: replies = %d, want the reply's placeholder", a.threadPanel.ReplyCount())
	}
	replyLocalTS := a.threadPanel.Replies()[0].TS

	a.Update(sentAnswer(localTS))
	a.Update(ThreadReplySendFailedMsg{ChannelID: "C1", ThreadTS: localTS, LocalTS: replyLocalTS, Reason: "invalid_thread_ts"})

	if n := a.threadPanel.ReplyCount(); n != 0 {
		t.Errorf("replies = %d (%+v), want none", n, a.threadPanel.Replies())
	}
}

func TestSendLandingLeavesAnotherOpenThreadAlone(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(0)
	a.openThreadForSelectedMessage()
	a.threadCompose.SetValue("reply")

	a.Update(sentAnswer(localTS))

	if got := a.threadPanel.ThreadTS(); got != pendingEarlierTS {
		t.Errorf("thread ts = %q, want %q", got, pendingEarlierTS)
	}
	if got := a.threadPanel.ParentMsg().Text; got != "earlier" {
		t.Errorf("parent text = %q, want the earlier message", got)
	}
	if slots := a.threadCompose.Slots(); len(slots) != 1 || slots[0].ThreadTS != pendingEarlierTS {
		t.Errorf("thread composer slots = %+v, want it on %q", slots, pendingEarlierTS)
	}
}

// A failed send leaves a thread opened on its placeholder with no
// message, as a deleted parent does, so it closes the same way.
func TestFailedSendClosesThreadOpenedOnIt(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(len(a.messagepane.Messages()) - 1)
	a.openThreadForSelectedMessage()

	a.Update(MessageSendFailedMsg{ChannelID: "C1", LocalTS: localTS, Reason: "network"})

	if a.threadVisible || !a.threadPanel.IsEmpty() {
		t.Errorf("threadVisible=%v ts=%q, want the thread closed", a.threadVisible, a.threadPanel.ThreadTS())
	}
}

func TestFailedSendLeavesAnotherOpenThreadAlone(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(0)
	a.openThreadForSelectedMessage()

	a.Update(MessageSendFailedMsg{ChannelID: "C1", LocalTS: localTS, Reason: "network"})

	if !a.threadVisible || a.threadPanel.ThreadTS() != pendingEarlierTS {
		t.Errorf("threadVisible=%v ts=%q, want the thread still open on %q", a.threadVisible, a.threadPanel.ThreadTS(), pendingEarlierTS)
	}
}

// CloseThread refuses during an upload, so the close waits for it, as
// for a deleted parent.
func TestFailedSendDuringUploadClosesThreadAfter(t *testing.T) {
	a, localTS := pendingParentApp(t)
	a.messagepane.SelectByIndex(len(a.messagepane.Messages()) - 1)
	a.openThreadForSelectedMessage()
	a.threadCompose.SetValue("caption")
	a.threadCompose.AddAttachment(core.PendingAttachment{Filename: "t.png", Bytes: []byte("x")})
	a.setUploaderForTest(func(_, _, _ string, _ []core.PendingAttachment) tea.Cmd { return nil })
	a.submitWithAttachments(&a.threadCompose)
	if !a.threadCompose.Uploading() {
		t.Fatal("setup: thread composer is not uploading")
	}

	a.Update(MessageSendFailedMsg{ChannelID: "C1", LocalTS: localTS, Reason: "network"})
	if !a.threadVisible {
		t.Fatal("thread closed mid-upload")
	}
	a.Update(UploadResultMsg{Err: errors.New("invalid_thread_ts")})

	if a.threadVisible {
		t.Error("thread still open after the upload ended")
	}
}

// MessageSentMsg without a LocalTS (no placeholder to swap) must not put
// a thread into the closed panel, whose ts is "" too.
func TestSendWithoutPlaceholderOpensNoThread(t *testing.T) {
	a, _ := pendingParentApp(t)

	a.Update(sentAnswer(""))

	if !a.threadPanel.IsEmpty() {
		t.Errorf("thread ts = %q, want no thread", a.threadPanel.ThreadTS())
	}
}
