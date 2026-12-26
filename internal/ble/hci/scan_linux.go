//go:build linux

package hci

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"golang.org/x/sys/unix"
)

const (
	OpLESetScanParams = 0x200b // OGF 0x08 (LE), OCF 0x000b
	OpLESetScanEnable = 0x200c // OGF 0x08 (LE), OCF 0x000c

	statusCmdDisallowed = 0x0c

	minScanTicks = 0x0004 // 2.5 ms
	maxScanTicks = 0x4000 // 10.24 s
	hciTick      = 625 * time.Microsecond
)

// ScanTicks converts a duration into HCI LE scan units of 0.625 ms, clamped to [0x0004, 0x4000].
func ScanTicks(d time.Duration) uint16 {
	if d <= 0 {
		return minScanTicks
	}
	ticks := math.Round(float64(d) / float64(hciTick))
	if ticks < minScanTicks {
		return minScanTicks
	}
	if ticks > maxScanTicks {
		return maxScanTicks
	}
	return uint16(ticks)
}

// ApplyScan configures and enables or disables LE scanning on a raw HCI socket with duplicate filtering off.
func ApplyScan(index uint16, enable, active bool, interval, window time.Duration) error {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.BTPROTO_HCI)
	if err != nil {
		return fmt.Errorf("HCI socket: %w", err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrHCI{Dev: index, Channel: unix.HCI_CHANNEL_RAW}); err != nil {
		return fmt.Errorf("bind HCI socket: %w", err)
	}

	// Disable any running scan first: controllers may reject LE Set Scan Parameters while scanning is enabled.
	if err := sendScanCmd(fd, OpLESetScanEnable, scanEnableCmd(false), true); err != nil {
		return fmt.Errorf("disable LE scan: %w", err)
	}
	if !enable {
		return nil
	}

	iv := ScanTicks(interval)
	win := ScanTicks(window)
	if win > iv {
		win = iv
	}
	if err := sendScanCmd(fd, OpLESetScanParams, scanParamsCmd(active, iv, win), false); err != nil {
		return fmt.Errorf("LE Set Scan Parameters: %w", err)
	}
	if err := sendScanCmd(fd, OpLESetScanEnable, scanEnableCmd(true), false); err != nil {
		return fmt.Errorf("enable LE scan: %w", err)
	}
	return nil
}

// cmdCompleteTimeout bounds the wait for a command the controller answers at once.
const cmdCompleteTimeout = cmdStatusTimeout

func sendScanCmd(fd int, op uint16, pkt []byte, ignoreDisallowed bool) error {
	if err := unix.SetsockoptString(fd, unix.SOL_HCI, hciFilterOpt, string(cmdCompleteFilter(op))); err != nil {
		return fmt.Errorf("HCI filter: %w", err)
	}
	if _, err := unix.Write(fd, pkt); err != nil {
		if errors.Is(err, unix.EPERM) {
			err = fmt.Errorf("%w (needs CAP_NET_RAW)", err)
		}
		return err
	}
	buf := make([]byte, 260)
	deadline := time.Now().Add(cmdCompleteTimeout)
	for {
		n, err := readUntil(fd, buf, deadline)
		if err != nil {
			return fmt.Errorf("waiting for controller: %w", err)
		}
		st, ok := cmdComplete(buf[:n], op)
		if !ok {
			continue
		}
		if st == 0 || (ignoreDisallowed && st == statusCmdDisallowed) {
			return nil
		}
		return fmt.Errorf("HCI status %#02x", st)
	}
}

func scanParamsCmd(active bool, interval, window uint16) []byte {
	scanType := byte(0x00)
	if active {
		scanType = 0x01
	}
	pkt := make([]byte, 11)
	pkt[0] = hciCommandPkt
	binary.LittleEndian.PutUint16(pkt[1:3], OpLESetScanParams)
	pkt[3] = 7
	pkt[4] = scanType
	binary.LittleEndian.PutUint16(pkt[5:7], interval)
	binary.LittleEndian.PutUint16(pkt[7:9], window)
	pkt[9] = 0x00  // Own_Address_Type: Public
	pkt[10] = 0x00 // Scanning_Filter_Policy: Accept all
	return pkt
}

func scanEnableCmd(enable bool) []byte {
	en := byte(0x00)
	if enable {
		en = 0x01
	}
	pkt := make([]byte, 6)
	pkt[0] = hciCommandPkt
	binary.LittleEndian.PutUint16(pkt[1:3], OpLESetScanEnable)
	pkt[3] = 2
	pkt[4] = en
	pkt[5] = 0x00 // Filter_Duplicates: disabled
	return pkt
}
