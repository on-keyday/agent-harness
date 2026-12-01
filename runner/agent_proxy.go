package runner

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// proxyHandlerState bundles the inputs the agent-proxy ceremony needs from
// the runner: the current server-conn CID (for collision detection and the
// SetProxy allocate-side construction) and whether the server conn is live.
// Extracted as a struct so the validation logic is pure-function-testable
// without spinning up real endpoints.
type proxyHandlerState struct {
	serverCID     objproto.ConnectionID
	hasServerConn bool
}

// agentProxySourceAllowed reports whether a proxy request from cid is served.
// Only a loopback source is: the agents this proxy exists for run on the
// runner's own host and dial it at a loopback address (checkProxyViaDialsLoopback),
// while the same listen socket also takes the server's reverse dial and may be
// reachable from the internet. Nothing in a ProxyRequest is proven (its task_id
// is only claimed and not checked, see validateProxyRequest), so without this
// any host that reaches the socket gets a forwarding path to the server and
// makes the runner ask the server to walk its chain.
func agentProxySourceAllowed(cid objproto.ConnectionID) bool {
	return cid.Addr.Addr().Unmap().IsLoopback()
}

// validateProxyRequest computes the response status for a given agent CID.
//
// taskID is not checked against this runner's tasks. It is only claimed, so
// the check authenticated nothing: the server authenticates whatever comes
// through the proxy (ticket, credential or PSK), and a client on this host
// holding a credential task has an id the runner never ran. With
// agentProxySourceAllowed limiting requests to this host, what the check still
// stopped was a local process without a live task id reaching the server, which
// then refuses it. taskID stays on the wire for the established-proxy log line.
// UnknownTask is therefore never sent.
func (s *proxyHandlerState) validateProxyRequest(agentCID objproto.ConnectionID, taskID protocol.TaskID) protocol.ProxyEstablishResponse {
	_ = taskID
	if !s.hasServerConn {
		return protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_ServerNotConnected}
	}
	if agentCID.ID == s.serverCID.ID {
		return protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_IdCollision}
	}
	return protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_Ok}
}

// allocateCID constructs the SetProxy "allocate" CID. It uses the server's
// transport + addr (so the forward goes via the existing server-conn entry
// in transport.connMap) with the agent's connection_id (so the server sees
// a new conn rather than collision with the runner-server conn).
func (s *proxyHandlerState) allocateCID(agentCID objproto.ConnectionID) objproto.ConnectionID {
	return objproto.NewConnectionID(s.serverCID.Transport, s.serverCID.Addr, agentCID.ID)
}

// chainedRelayTimeout is how long runAgentProxyCeremony waits for the server
// to reply to RequestChainedRelay before rejecting the agent with InternalError.
const chainedRelayTimeout = 10 * time.Second

// runAgentProxyCeremony validates the request, asks the server to set up any
// required chained relay (RequestChainedRelay step), calls SetProxy on the
// local endpoint when the server confirms Ok or Direct, and sends the
// EstablishResponse back to the agent on pc. Caller is responsible for
// pc.Close() AFTER this returns (per spec ordering constraint:
// SetProxy → ack → Close).
//
// sess may be nil if the runner has no active server connection; in that case
// validateProxyRequest returns ServerNotConnected and the chained-relay step
// is skipped entirely.
func runAgentProxyCeremony(
	ctx context.Context,
	logger *slog.Logger,
	st *proxyHandlerState,
	ep objproto.Endpoint,
	pc *peer.Conn,
	req protocol.ProxyRequest,
	sess *Session,
) error {
	agentCID := pc.Connection().ConnectionID()
	resp := st.validateProxyRequest(agentCID, req.TaskId)

	if resp.Status == protocol.ProxyEstablishStatus_Ok {
		// Phase B + chained relay: before installing the local SetProxy, ask
		// the server to set up the upstream hops (if any). The server replies
		// with ChainedRelayStatus_Ok (chain ready) or ChainedRelayStatus_Direct
		// (runner is directly registered — no chain needed). Any other status
		// means the upstream setup failed and we must reject the agent.
		if sess != nil {
			slotID := agentCID.ID

			// One request per slot; requests for different agents' slots run
			// side by side, each answer naming its slot.
			ch, err := sess.BeginChainedRelay(slotID)
			if err != nil {
				if logger != nil {
					logger.Warn("chained-relay: this slot already has a request in flight", "err", err, "slot_id", slotID)
				}
				resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
			} else {
				defer sess.EndChainedRelay(slotID)
				// Build and send RunnerMessage{RequestChainedRelay{slot_id}}.
				var rm protocol.RunnerMessage
				rm.Kind = protocol.RunnerMessageType_RequestChainedRelay
				rm.SetRequestChainedRelay(protocol.RequestChainedRelay{SlotId: slotID})
				payload := rm.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})
				if err := sess.Sender.Send(payload); err != nil {
					if logger != nil {
						logger.Error("chained-relay: send RequestChainedRelay failed", "err", err, "slot_id", slotID)
					}
					resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
				} else {
					// Wait for the server's ChainedRelayResponse (or timeout/cancel).
					timer := time.NewTimer(chainedRelayTimeout)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						if logger != nil {
							logger.Warn("chained-relay: context cancelled waiting for response", "slot_id", slotID)
						}
						resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
					case <-timer.C:
						if logger != nil {
							logger.Warn("chained-relay: timeout waiting for ChainedRelayResponse", "slot_id", slotID)
						}
						resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
					case cr := <-ch:
						switch cr.Status {
						case protocol.ChainedRelayStatus_Ok, protocol.ChainedRelayStatus_Direct:
							// Upstream chain is ready (or runner is direct). Proceed to local SetProxy.
							if logger != nil {
								logger.Info("chained-relay: server responded", "status", cr.Status, "slot_id", slotID)
							}
						default:
							if logger != nil {
								logger.Warn("chained-relay: server returned non-Ok status",
									"status", cr.Status, "slot_id", slotID)
							}
							resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
						}
					}
				}
			}
		}
	}

	if resp.Status == protocol.ProxyEstablishStatus_Ok {
		alloc := st.allocateCID(agentCID)
		if err := ep.SetProxy(agentCID, alloc); err != nil {
			if logger != nil {
				logger.Error("agent proxy: SetProxy failed",
					"agent_cid", agentCID.String(),
					"alloc_cid", alloc.String(),
					"err", err)
			}
			// Convert the validation success → InternalError so the agent
			// gets an explicit signal (rather than just observing the conn
			// close). Fall through to the SendMessage path below.
			resp = protocol.ProxyEstablishResponse{Status: protocol.ProxyEstablishStatus_InternalError}
		} else {
			if logger != nil {
				logger.Info("agent proxy: established",
					"agent_cid", agentCID.String(),
					"alloc_cid", alloc.String(),
					"task_id", fmt.Sprintf("%x", req.TaskId.Id))
			}
		}
	}

	// Send response on the active peer.Conn. Order: SetProxy (above) →
	// SendMessage (here) → caller's pc.Close().
	var envelope protocol.ProxyControl
	envelope.Kind = protocol.ProxyControlKind_EstablishResponse
	envelope.SetEstablishResponse(resp)
	payload := envelope.MustAppend([]byte{byte(appwire.AppKind_AgentProxyControl)})
	if _, _, err := pc.Connection().SendMessage(payload); err != nil {
		return fmt.Errorf("send EstablishResponse: %w", err)
	}
	return nil
}
