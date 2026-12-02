//go:build linux

package hci

// LE Set Host Channel Classification marks BLE data channels as bad, so the controller leaves them out of the
// channel map of the connections it makes. Neither the kernel nor BlueZ sends it, so the proxy does, on a raw HCI
// socket as for ConnUpdate. A reset clears it: the controller is reset each time it powers on, so callers send it
// again after that.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
)

const (
	evCmdComplete      = 0x0e
	opLESetChannelMap  = 0x2014 // OGF 0x08 (LE), OCF 0x0014
	statusUnknownCmd   = 0x01
	statusUnsupported  = 0x11 // Unsupported Feature or Parameter Value
	cmdCompleteTimeout = cmdStatusTimeout
)

// ErrNoChannelClassification is returned when the controller does not have the command.
var ErrNoChannelClassification = errors.New("the controller does not support LE Set Host Channel Classification")

// SetChannelClassification sends LE Set Host Channel Classification with m to the controller with the given index,
// and waits for the controller's answer.
func SetChannelClassification(index uint16, m ble.ChannelMap) error {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.BTPROTO_HCI)
	if err != nil {
		return fmt.Errorf("HCI socket: %w", err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrHCI{Dev: index, Channel: unix.HCI_CHANNEL_RAW}); err != nil {
		return fmt.Errorf("bind HCI socket: %w", err)
	}
	if err := unix.SetsockoptString(fd, unix.SOL_HCI, hciFilterOpt, string(cmdCompleteFilter(opLESetChannelMap))); err != nil {
		return fmt.Errorf("HCI filter: %w", err)
	}
	if _, err := unix.Write(fd, channelMapCmd(m)); err != nil {
		if errors.Is(err, unix.EPERM) {
			err = fmt.Errorf("%w (needs CAP_NET_RAW)", err)
		}
		return fmt.Errorf("send LE Set Host Channel Classification: %w", err)
	}
	buf := make([]byte, 260)
	deadline := time.Now().Add(cmdCompleteTimeout)
	for {
		n, err := readUntil(fd, buf, deadline)
		if err != nil {
			return fmt.Errorf("waiting for the controller: %w", err)
		}
		st, ok := cmdComplete(buf[:n], opLESetChannelMap)
		if !ok {
			continue
		}
		switch st {
		case 0:
			return nil
		case statusUnknownCmd, statusUnsupported:
			return ErrNoChannelClassification
		}
		return fmt.Errorf("controller refused LE Set Host Channel Classification: HCI status %#02x", st)
	}
}

// cmdCompleteFilter is struct hci_ufilter for the Command Complete event of op, and Command Status, by which a
// controller may also refuse a command it does not know.
func cmdCompleteFilter(op uint16) []byte {
	b := make([]byte, hciFilterLen)
	binary.NativeEndian.PutUint32(b[0:], 1<<hciEventPkt)
	binary.NativeEndian.PutUint32(b[4:], 1<<evCmdComplete|1<<evCmdStatus)
	binary.LittleEndian.PutUint16(b[12:], op)
	return b
}

// channelMapCmd builds the HCI LE Set Host Channel Classification command packet.
func channelMapCmd(m ble.ChannelMap) []byte {
	return append([]byte{hciCommandPkt, opLESetChannelMap & 0xff, opLESetChannelMap >> 8, byte(len(m))}, m[:]...)
}

// cmdComplete parses a Command Complete or Command Status event for op and returns its status.
func cmdComplete(b []byte, op uint16) (status byte, ok bool) {
	if len(b) < 7 || b[0] != hciEventPkt {
		return 0, false
	}
	switch b[1] {
	case evCmdComplete: // ncmd, opcode, status
		if binary.LittleEndian.Uint16(b[4:]) == op {
			return b[6], true
		}
	case evCmdStatus: // status, ncmd, opcode
		if binary.LittleEndian.Uint16(b[5:]) == op {
			return b[3], true
		}
	}
	return 0, false
}
