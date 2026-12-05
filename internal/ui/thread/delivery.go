package thread

import (
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui/messages"
)

// Delivery status on own messages, for engines that report it (Matrix
// bridges such as Signal; see core.Delivery). Slack reports none, so
// these are never called there.

// SetDelivery records a delivery status for the parent or reply with
// ts, under core.Delivery.Update's rules. It reports whether anything
// changed.
func (m *Model) SetDelivery(ts string, d core.Delivery) bool {
	msg := m.messageByTS(ts)
	if msg == nil {
		return false
	}
	next := msg.Delivery.Update(d)
	if next == msg.Delivery {
		return false
	}
	// A wider mark ("✗ not delivered") can wrap the header.
	m.list.HoldBottom()
	msg.Delivery = next
	m.InvalidateCache()
	return true
}

// MarkReadThrough marks the parent and every reply at or before ts
// read, where its status allows. It reports whether anything changed.
func (m *Model) MarkReadThrough(ts string) bool {
	changed := false
	mark := func(msg *messages.MessageItem) {
		if msg.TS == "" || msg.TS > ts {
			return
		}
		if next := msg.Delivery.Read(); next != msg.Delivery {
			if !changed {
				m.list.HoldBottom()
			}
			msg.Delivery = next
			changed = true
		}
	}
	mark(&m.parent)
	for i := range m.replies {
		mark(&m.replies[i])
	}
	if changed {
		m.InvalidateCache()
	}
	return changed
}

func (m *Model) messageByTS(ts string) *messages.MessageItem {
	if m.parent.TS == ts {
		return &m.parent
	}
	for i := range m.replies {
		if m.replies[i].TS == ts {
			return &m.replies[i]
		}
	}
	return nil
}
