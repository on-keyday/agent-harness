package server

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// runner dial add / ls / rm — gated on runner_admin by authority.CentralCap
// (docs/superpowers/specs/2026-11-04-persistent-reverse-dial-and-runner-kick-design.md).

const (
	dialMaxCandidates     = 8
	dialMaxCandidateBytes = 512
	dialMaxLabel          = 64
)

func (h *TaskHandler) handleRunnerDialAdd(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerDialAddRequest) {
	status, id := h.runnerDialAdd(conn, p, r)
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerDialAdd, RequestId: requestID}
	resp.SetRunnerDialAdd(protocol.RunnerDialAddResponse{Status: status, Id: id})
	respondAgent(conn, resp)
}

func (h *TaskHandler) runnerDialAdd(conn ConnHandle, p gate.Principal, r *protocol.RunnerDialAddRequest) (protocol.RunnerDialStatus, uint32) {
	if h.RunnerDials == nil || h.Dials == nil || h.RunnerKeys == nil {
		return protocol.RunnerDialStatus_InvalidCandidates, 0
	}
	if len(r.Label) > dialMaxLabel || len(r.Candidates) == 0 || len(r.Candidates) > dialMaxCandidates {
		return protocol.RunnerDialStatus_InvalidCandidates, 0
	}
	cands := make([]string, 0, len(r.Candidates))
	total := 0
	for _, c := range r.Candidates {
		text, err := connauth.CanonicalDialRecordCandidate(string(c.Text))
		if err != nil {
			return protocol.RunnerDialStatus_InvalidCandidates, 0
		}
		total += len(text)
		if r.ViaRecord != 0 {
			// Literal addresses only, and not tested against this server's own dial legs:
			// the relay dials them, and the server cannot know which legs it has.
			// And with a random id (-*): the id is the slot it takes on the relay, which
			// two records must not share.
			if !connauth.IsLiteralCandidate(text) || !strings.HasSuffix(text, "-*") {
				return protocol.RunnerDialStatus_ViaRecordInvalidCandidates, 0
			}
		} else if h.DialLegs == nil || !h.DialLegs(connauth.CandidateTransport(text)) {
			return protocol.RunnerDialStatus_InvalidCandidates, 0
		}
		cands = append(cands, text)
	}
	if total > dialMaxCandidateBytes {
		return protocol.RunnerDialStatus_InvalidCandidates, 0
	}
	d := p.DialReach()
	key, err := h.runnerKeyForDial(d, string(r.KeyPrefix))
	switch {
	case errors.Is(err, ErrAmbiguousPrefix):
		return protocol.RunnerDialStatus_AmbiguousKey, 0
	case err != nil:
		return protocol.RunnerDialStatus_KeyNotFound, 0
	}
	// Under a host_set condition every candidate must be a host it admits.
	// No relayed record can be added: the relay dials its addresses from its
	// own network, which an address entry does not describe (R10). Checked
	// before anything is stored.
	if d.Conditioned() {
		if r.ViaRecord != 0 {
			return protocol.RunnerDialStatus_OutsideCondition, 0
		}
		for _, c := range cands {
			if obj, ok := dialCandidateObject(c); !ok || !d.Admits(obj) {
				return protocol.RunnerDialStatus_OutsideCondition, 0
			}
		}
	}
	// A relay the caller does not reach answers as one that does not exist
	// (R10, R11): routing through it would use a runner it was not given.
	if r.ViaRecord != 0 {
		if relay, ok := h.RunnerDials.Get(r.ViaRecord); ok && !h.dialRecordInReach(d, relay) {
			return protocol.RunnerDialStatus_ViaRecordNotFound, 0
		}
	}
	// The relay's record must exist and no candidate may already be a record's through the
	// same relay: the store checks both under the lock it adds under, so a `runner dial rm`
	// or unenroll of the relay cannot slip between. The relay record may itself be relayed.
	by := h.enrolledBy(conn.ConnectionID())
	rec, err := h.RunnerDials.AddChecked(RunnerDialRecord{Candidates: cands, Key: key.Key,
		Label: string(r.Label), AddedAt: time.Now().UTC(), AddedBy: by, ViaRecord: r.ViaRecord})
	switch {
	case errors.Is(err, ErrViaRecordNotFound):
		return protocol.RunnerDialStatus_ViaRecordNotFound, 0
	case errors.Is(err, ErrDuplicateCandidate):
		return protocol.RunnerDialStatus_DuplicateCandidate, 0
	case err != nil:
		slog.Error("runner dial add: store write failed", "err", err)
		return protocol.RunnerDialStatus_StoreFailed, 0
	}
	slog.Info("dial record added", "record", FormatDialRecordID(rec.ID), "candidates", cands,
		"key", keyPrefix(key.Key), "by", by)
	h.Dials.Add(rec)
	// A removal that ran between AddChecked and here stopped a loop that did not exist yet;
	// the loop just started would then dial a record the store no longer has.
	if _, ok := h.RunnerDials.Get(rec.ID); !ok {
		h.Dials.Stop(rec.ID)
	}
	return protocol.RunnerDialStatus_Ok, rec.ID
}

func (h *TaskHandler) handleRunnerDialList(conn ConnHandle, requestID uint32, p gate.Principal) {
	body := &protocol.RunnerDialListBody{}
	if h.Dials != nil {
		// Only the records in the caller's reach: a row carries candidates and
		// the last dial error, which are not another holder's to read (R11).
		d := p.DialReach()
		var rows []protocol.RunnerDialRow
		for _, row := range h.Dials.States() {
			if rec, ok := h.RunnerDials.Get(row.Id); ok && h.dialRecordInReach(d, rec) {
				rows = append(rows, row)
			}
		}
		body.SetRows(rows)
	}
	respondWithBody(conn, "runner_dial_list", body, func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerDialList, RequestId: requestID}
		resp.SetRunnerDialList(protocol.RunnerDialListResponse{RequestId: requestID, StreamId: streamID})
		respondAgent(conn, resp)
	})
}

func (h *TaskHandler) handleRunnerDialRemove(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerDialRemoveRequest) {
	status := protocol.RunnerDialStatus_Ok
	if h.RunnerDials == nil {
		status = protocol.RunnerDialStatus_NotFound
	} else if rec, ok := h.RunnerDials.Get(r.Id); ok && !h.dialRecordInReach(p.DialReach(), rec) {
		// Out of reach answers as a record that does not exist (R11).
		status = protocol.RunnerDialStatus_NotFound
	} else if _, deps, err := h.RunnerDials.RemoveIfNoDependents(r.Id); errors.Is(err, ErrDialHasDependents) {
		// Removing it would strand them (they could never connect); the operator removes
		// them first. Not a cascade: removing one record does not silently remove others.
		slog.Warn("runner dial rm refused: other records reach their runner through it",
			"record", FormatDialRecordID(r.Id), "dependents", formatDialRecordIDs(deps))
		status = protocol.RunnerDialStatus_ViaRecordInUse
	} else if errors.Is(err, ErrDialNotFound) {
		status = protocol.RunnerDialStatus_NotFound
	} else if err != nil {
		slog.Error("runner dial rm: store write failed; the record stays", "record", FormatDialRecordID(r.Id), "err", err)
		status = protocol.RunnerDialStatus_StoreFailed
	} else {
		// The live connection stays (D17): runner kick is what disconnects.
		if h.Dials != nil {
			h.Dials.Stop(r.Id)
		}
		slog.Info("dial record removed", "record", FormatDialRecordID(r.Id),
			"by", h.enrolledBy(conn.ConnectionID()))
	}
	resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerDialRemove, RequestId: requestID}
	resp.SetRunnerDialRemove(protocol.RunnerDialRemoveResponse{Status: status})
	respondAgent(conn, resp)
}

// removeDialsOfKey is runner unenroll's cascade (D5): every record bound to the
// key goes with it, loop and all. Returns the removed ids.
func (h *TaskHandler) removeDialsOfKey(rec RunnerKeyRecord) []uint32 {
	if h.RunnerDials == nil {
		return nil
	}
	var ids []uint32
	for _, d := range h.RunnerDials.RemoveByKey(rec.Key) {
		if h.Dials != nil {
			h.Dials.Stop(d.ID)
		}
		ids = append(ids, d.ID)
	}
	return ids
}

// formatDialRecordIDs shows record ids as `runner dial ls` prints them.
func formatDialRecordIDs(ids []uint32) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = FormatDialRecordID(id)
	}
	return out
}
