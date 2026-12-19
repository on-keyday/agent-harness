package protocol

// Maintenance operations (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md):
// the bounds a machine's operation list keeps, shared by the runner's roots
// file and the server's maintenance.json.

const (
	// MaxMaintenanceNameLen bounds an operation's name.
	MaxMaintenanceNameLen = 32
	// MaxMaintenanceListBytes bounds a runner's advertised list, summed with
	// MaintenanceEntryBytes, so maintenance_targets fits one control datagram
	// (1170 B; the wire test pins the worst case at this sum).
	MaxMaintenanceListBytes = 1100
)

// DefaultMaintenanceName is the operation an entry without a name is: the
// update runner update has always run.
const DefaultMaintenanceName = "update"

// ValidMaintenanceName is 1-32 bytes of [a-z0-9-], starting with a letter.
func ValidMaintenanceName(s string) bool {
	if len(s) == 0 || len(s) > MaxMaintenanceNameLen || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// MaintenanceEntryBytes is what one (target, name) pair costs in the
// advertised list: the two strings with their length bytes and the flag byte.
func MaintenanceEntryBytes(target, name string) int {
	return len(target) + len(name) + 3
}
