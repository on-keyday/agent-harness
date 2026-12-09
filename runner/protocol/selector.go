package protocol

import "net"

// Target is the runner a selector names, in the form its operator typed it:
// the hostname, the runner id's hex, the IP, or the connection id. "" for any
// (and for a kind whose payload is missing). A refusal or a wait reason names
// the runner with it, so it tells the caller nothing the caller did not send.
func (s RunnerSelector) Target() string {
	switch s.Kind {
	case RunnerSelectorKind_ByRunnerId:
		if v := s.RunnerId(); v != nil {
			return v.Hex()
		}
	case RunnerSelectorKind_ByHostname:
		if v := s.Hostname(); v != nil {
			return string(v.Name)
		}
	case RunnerSelectorKind_ByIp:
		if v := s.IpAddr(); v != nil {
			return net.IP(v.Addr).String()
		}
	case RunnerSelectorKind_ByConnId:
		if v := s.ConnId(); v != nil && v.TransportLen != 0 {
			return v.ToObjproto().String()
		}
	}
	return ""
}
