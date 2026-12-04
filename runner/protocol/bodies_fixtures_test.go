package protocol



// Fixtures built exactly as today's senders build them (no field this change
// adds is set).
func fixtureHello() RunnerHello {
	var h RunnerHello
	h.Version = 1
	h.RunnerId.Id[0] = 7
	h.SetHostname([]byte("host-a"))
	h.SetGoos([]byte("linux"))
	h.MaxTasks = 4
	roots := make([]AllowedRoot, 2)
	roots[0].SetPath([]byte("/w/one"))
	roots[1].SetPath([]byte("/w/two"))
	h.SetAllowedRoots(roots)
	h.SetAgentBin([]byte("claude"))
	h.SetSkillsInjected(true)
	h.SetRootModesPresent(true)
	h.SetRootModes(make([]TaskWorkMode, 2))
	var p AgentProfileName
	p.SetName([]byte("claude"))
	h.SetAgentProfiles([]AgentProfileName{p})
	h.Held.HoldId.Id[0] = 9
	h.Held.SetTasks(make([]HeldTask, 1))
	return h
}

func fixtureResponse() RunnerHelloResponse {
	var r RunnerHelloResponse
	r.YourRunnerId.Id[0] = 7
	r.SetAccepted(make([]TaskID, 2))
	return r
}

func fixtureConfig() RunnerConfig {
	var c RunnerConfig
	c.MaxTasks = 4
	roots := make([]AllowedRoot, 2)
	roots[0].SetPath([]byte("/w/one"))
	roots[1].SetPath([]byte("/w/two"))
	c.SetAllowedRoots(roots)
	c.SetRootModes(make([]TaskWorkMode, 2))
	c.SetErrorPresent(true)
	c.SetError([]byte("bad"))
	return c
}

