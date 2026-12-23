package cli

import (
	"context"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// OverviewBoardWith fetches the board half of the overview over c: every
// topic's counts, and the newest message of the topics OverviewHeadTopics
// names. A head read that fails or finds the topic gone leaves that topic
// without a head; the failure of the whoami or of the topic listing is an
// error.
//
// It asks whoami first and reads the board only when the caller may: the
// server records a refused request as a caps request waiting on the operator,
// and looking at a summary asks for nothing. withheld says the board was left
// unread for want of board_observe.
func (c *Client) OverviewBoardWith(ctx context.Context) (topics []BoardTopicRow, newest map[string]*BoardMessage, withheld bool, err error) {
	who, err := WhoAmIWith(ctx, c)
	if err != nil {
		return nil, nil, false, err
	}
	if !authority.MaySatisfy(protocol.TaskControlKind_BoardTopics, who.Capabilities) {
		return nil, nil, true, nil
	}
	topics, err = c.BoardTopics(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	newest = map[string]*BoardMessage{}
	for _, name := range OverviewHeadTopics(topics) {
		msgs, found, rerr := c.BoardReadPage(ctx, name, 0, 1)
		if rerr != nil || !found || len(msgs) == 0 {
			continue
		}
		m := msgs[0]
		newest[name] = &m
	}
	return topics, newest, false, nil
}

// OverviewWith fetches every input of the overview over c and builds it. Only
// the snapshot's failure is returned: conns, forwards, the board and the
// caps-request list each carry their own error into the section they feed.
func (c *Client) OverviewWith(ctx context.Context, now time.Time) (Overview, error) {
	lr, err := c.Snapshot(ctx)
	if err != nil {
		return Overview{}, err
	}
	in := OverviewInput{Runners: lr.Runners, RunnersWithheld: lr.RunnersWithheld(), RunnersLimited: lr.RunnersLimited(), Tasks: lr.Tasks}
	in.Conns, in.ConnsErr = c.ConnListWith(ctx)
	in.Forwards, in.ForwardsErr = c.PortForwardListWith(ctx, ForwardListQuery{})
	in.Topics, in.Newest, in.TopicsWithheld, in.TopicsErr = c.OverviewBoardWith(ctx)
	in.CapsRequests, _, in.CapsRequestsErr = c.CapsRequestList(ctx)
	return BuildOverview(in, now), nil
}
