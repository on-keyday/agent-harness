package protocol

// MaxRunnerTasks is the most tasks one runner may run. The answer to a
// bodies_v2 runner's hello carries one bit per held task in a single
// datagram, and 8192 bits are 1 KiB, which fits the ~1170-byte budget with the
// rest of the answer (docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md,
// B10). TestAnswerWithFullBitmapFitsDatagram pins that.
const MaxRunnerTasks = 8192

// EncodeAcceptedBitmap is RunnerHelloResponse.accepted_bitmap for a report of
// n held tasks: bit i (byte i/8, bit i%8 from the least significant bit) is
// set when accepted(i).
func EncodeAcceptedBitmap(n int, accepted func(i int) bool) []byte {
	bm := make([]byte, (n+7)/8)
	for i := 0; i < n; i++ {
		if accepted(i) {
			bm[i/8] |= 1 << (i % 8)
		}
	}
	return bm
}

// DecodeAcceptedBitmap reads a bitmap for a report of n held tasks. ok is false
// when its length is not ceil(n/8); the caller then accepts nothing, the same
// polarity as an empty accepted list.
func DecodeAcceptedBitmap(bm []byte, n int) (accepted []bool, ok bool) {
	if n < 0 || len(bm) != (n+7)/8 {
		return nil, false
	}
	accepted = make([]bool, n)
	for i := range accepted {
		accepted[i] = bm[i/8]&(1<<(i%8)) != 0
	}
	return accepted, true
}
