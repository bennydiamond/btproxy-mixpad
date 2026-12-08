package hci

// Monitor channel packets start with a header of three little-endian 16-bit fields: opcode, controller index
// and payload length. Opcode 3 carries an HCI event: event code, parameter length, parameters.
const (
	monHdrLen    = 6
	monCommandPk = 2
	monEventPk   = 3
)

// insn is a classic BPF instruction, laid out like the kernel's struct sock_filter.
type insn struct {
	code   uint16
	jt, jf uint8
	k      uint32
}

const (
	bpfLdAbsB = 0x30 // BPF_LD | BPF_B | BPF_ABS: A = packet[k]
	bpfJeqK   = 0x15 // BPF_JMP | BPF_JEQ | BPF_K: if A == k skip jt, else skip jf
	bpfRetK   = 0x06 // BPF_RET | BPF_K: accept k bytes (0 drops the packet)
)

// filterProg is a socket filter that passes LE advertising report events and LE scan commands of one
// controller. The monitor channel copies every HCI packet of every controller to each reader, ACL data of
// active connections included; the filter drops the rest in the kernel, so the proxy wakes up only for what
// it uses.
func filterProg(index uint16) []insn {
	const (
		accept = 19
		reject = 20
	)
	return []insn{
		{bpfLdAbsB, 0, 0, 2}, {bpfJeqK, 0, reject - 2, uint32(index & 0xff)}, // 0..1: index low
		{bpfLdAbsB, 0, 0, 3}, {bpfJeqK, 0, reject - 4, uint32(index >> 8)}, // 2..3: index high
		{bpfLdAbsB, 0, 0, 1}, {bpfJeqK, 0, reject - 6, 0}, // 4..5: opcode high
		{bpfLdAbsB, 0, 0, 0},                                               // 6: opcode low
		{bpfJeqK, 0, 5, monEventPk},                                        // 7: event -> 8, else -> 13
		{bpfLdAbsB, 0, 0, monHdrLen}, {bpfJeqK, 0, reject - 10, evtLEMeta}, // 8..9: LE Meta
		{bpfLdAbsB, 0, 0, monHdrLen + 2},                                  // 10: LE Meta subevent
		{bpfJeqK, accept - 12, 0, subLEAdvReport},                         // 11
		{bpfJeqK, accept - 13, reject - 13, subLEExtAdvReport},            // 12
		{bpfJeqK, 0, reject - 14, monCommandPk},                           // 13: command packet
		{bpfLdAbsB, 0, 0, monHdrLen + 1}, {bpfJeqK, 0, reject - 16, 0x20}, // 14..15: OGF 0x08 (0x20xx)
		{bpfLdAbsB, 0, 0, monHdrLen},              // 16: OCF
		{bpfJeqK, accept - 18, 0, 0x0b},           // 17: LE Set Scan Parameters
		{bpfJeqK, accept - 19, reject - 19, 0x0c}, // 18: LE Set Scan Enable
		{bpfRetK, 0, 0, 0xffff},                   // 19: accept
		{bpfRetK, 0, 0, 0},                        // 20: reject
	}
}
