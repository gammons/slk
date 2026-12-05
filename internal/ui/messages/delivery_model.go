package messages

import "github.com/gammons/slk/internal/core"

// Delivery status on own messages, for engines that report it (Matrix
// bridges such as Signal; see core.Delivery). Slack reports none, so
// these are never called there.

// SetDelivery records a delivery status for the message with ts, under
// core.Delivery.Update's rules. It reports whether anything changed.
func (m *Model) SetDelivery(ts string, d core.Delivery) bool {
	for i, msg := range m.messages {
		if msg.TS == ts {
			next := msg.Delivery.Update(d)
			if next == msg.Delivery {
				return false
			}
			// A wider mark ("✗ not delivered") can wrap the header.
			m.list.HoldBottom()
			m.messages[i].Delivery = next
			m.dropCache("SetDelivery")
			m.dirty()
			return true
		}
	}
	return false
}

// MarkReadThrough marks every message at or before ts read, where its
// status allows (core.Delivery.Read). It reports whether anything
// changed.
func (m *Model) MarkReadThrough(ts string) bool {
	changed := false
	for i, msg := range m.messages {
		if msg.TS > ts {
			continue
		}
		if next := msg.Delivery.Read(); next != msg.Delivery {
			if !changed {
				m.list.HoldBottom()
			}
			m.messages[i].Delivery = next
			changed = true
		}
	}
	if changed {
		m.dropCache("MarkReadThrough")
		m.dirty()
	}
	return changed
}
