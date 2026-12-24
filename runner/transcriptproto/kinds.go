package transcriptproto

import "github.com/on-keyday/agent-harness/runner/agentrecord"

// StoreKinds are the store kinds runner/transcript reads, as a profile names
// them (transcriptStore). The runner passes a kind through without this list;
// it is here for a client that offers the kinds to choose from (the
// transcript_read grant condition), which cannot import the stores.
var StoreKinds = []string{"claude", "codex", "pi", "agy", "opencode", "kiro", agentrecord.Agent}
