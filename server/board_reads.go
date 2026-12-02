package server

import (
	"github.com/on-keyday/agent-harness/agentboard"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The board reads a request makes (spec §5.6/§5.7, D17, authz gate P4 Task 3).
// Each takes a gate.TopicRead -- an agent's read or subscription permit, or the
// operator face's board_observe admission -- and reads only what it covers;
// anything else answers as an absent topic. G2 (gate.RawStoreAccess) lets only
// these functions, and the internal paths listed there, call the raw reads.

func (h *TaskHandler) boardListRetained(r gate.TopicRead, topic string) ([]agentboard.RetainedMessage, bool) {
	if !r.CoversRead(topic) {
		return nil, false
	}
	return h.Board.ListRetained(topic)
}

// boardOwnRetained is a topic's retained rows as agent_list_retained returns
// them: every row when r covers the topic, else only the rows the caller's
// own board identity published (ownOnly), and none for a caller with no
// board identity (reach spec D15).
func (h *TaskHandler) boardOwnRetained(r gate.TopicRead, own *agentboard.ConnState, topic string) (msgs []agentboard.RetainedMessage, found, ownOnly bool) {
	all, found := h.Board.ListRetained(topic)
	if !found || r.CoversRead(topic) {
		return all, found, false
	}
	if own == nil {
		return nil, true, true
	}
	_, self, _, _ := own.Identity()
	for _, m := range all {
		if m.FromTask == self {
			msgs = append(msgs, m)
		}
	}
	return msgs, true, true
}

func (h *TaskHandler) boardListRetracted(r gate.TopicRead, topic string) ([]agentboard.RetainedMessage, bool) {
	if !r.CoversRead(topic) {
		return nil, false
	}
	return h.Board.ListRetracted(topic)
}

func (h *TaskHandler) boardPage(r gate.TopicRead, topic string, beforeSeq uint64, limit int) ([]agentboard.RetainedMessage, error) {
	if !r.CoversRead(topic) {
		return nil, errBoardNotPermitted
	}
	return h.Board.Page(topic, beforeSeq, limit)
}

func (h *TaskHandler) boardPageLive(r gate.TopicRead, topic string, beforeSeq uint64, limit int) ([]agentboard.RetainedMessage, error) {
	if !r.CoversRead(topic) {
		return nil, errBoardNotPermitted
	}
	return h.Board.PageLive(topic, beforeSeq, limit)
}

// boardRetained is one retained message by seq, when r covers its topic.
// Seqs are global and consecutive, so a message on another topic answers
// exactly as a missing one.
func (h *TaskHandler) boardRetained(r gate.TopicRead, seq uint64) (agentboard.RetainedMessage, bool) {
	m, ok := h.Board.Retained(seq)
	if !ok || !r.CoversRead(m.Topic) {
		return agentboard.RetainedMessage{}, false
	}
	return m, true
}

// boardListTopics is every topic's summary: a read of every topic.
func (h *TaskHandler) boardListTopics(r gate.TopicRead) []agentboard.BoardTopicSummary {
	if !r.All() {
		return nil
	}
	return h.Board.ListTopics()
}

func (h *TaskHandler) boardRetractedCount(r gate.TopicRead, topic string) (int, bool) {
	if !r.CoversRead(topic) {
		return 0, false
	}
	return h.Board.RetractedCount(topic)
}

func (h *TaskHandler) boardRetentionOf(r gate.TopicRead, topic string) (agentboard.Retention, int64, bool) {
	if !r.CoversRead(topic) {
		return agentboard.Retention{}, 0, false
	}
	return h.Board.RetentionOf(topic)
}

func (h *TaskHandler) boardRingFloor(r gate.TopicRead, topic string) uint64 {
	if !r.CoversRead(topic) {
		return 0
	}
	return h.Board.RingFloor(topic)
}

// boardListSubscribers is one topic's subscribers, or every task's
// subscriptions for topic "" (a read of every topic).
func (h *TaskHandler) boardListSubscribers(r gate.TopicRead, topic string) []agentboard.SubscriberRow {
	if (topic == "" && !r.All()) || (topic != "" && !r.CoversRead(topic)) {
		return nil
	}
	return h.Board.ListSubscribers(topic)
}

// boardArchives is one topic's archives, or every archive for topic "".
func (h *TaskHandler) boardArchives(r gate.TopicRead, topic string) ([]agentboard.ArchiveInfo, error) {
	if (topic == "" && !r.All()) || (topic != "" && !r.CoversRead(topic)) {
		return nil, nil
	}
	return h.Board.Archives(topic)
}

// boardArchiveOf is an archive whose source topic r covers; any other answers
// as a missing one.
func (h *TaskHandler) boardArchiveOf(r gate.TopicRead, id string) (agentboard.ArchiveInfo, bool, error) {
	info, ok, err := h.Board.ArchiveOf(id)
	if err != nil || !ok || !r.CoversRead(info.Topic) {
		return agentboard.ArchiveInfo{}, false, err
	}
	return info, true, nil
}

func (h *TaskHandler) boardArchivePage(r gate.TopicRead, id string, beforeSeq uint64, limit int) ([]agentboard.RetainedMessage, error) {
	if _, ok, err := h.boardArchiveOf(r, id); err != nil || !ok {
		return nil, errBoardNotPermitted
	}
	return h.Board.ArchivePage(id, beforeSeq, limit)
}

func (h *TaskHandler) boardArchivePageLive(r gate.TopicRead, id string, beforeSeq uint64, limit int) ([]agentboard.RetainedMessage, error) {
	if _, ok, err := h.boardArchiveOf(r, id); err != nil || !ok {
		return nil, errBoardNotPermitted
	}
	return h.Board.ArchivePageLive(id, beforeSeq, limit)
}
