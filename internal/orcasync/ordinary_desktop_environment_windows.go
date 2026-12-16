package orcasync

import (
	"slices"
	"strings"
	"unsafe"

	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

func desktopProcessEnvironment(process platform.LocalProcess, profile string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, process.PID)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	block := readDesktopProcessEnvironment(h)
	defer clear(block)
	return desktopEnvironmentMatches(block, profile) && process.Matches()
}

func readDesktopProcessEnvironment(h windows.Handle) []uint16 {
	var basic windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil) != nil ||
		basic.PebBaseAddress == nil {
		return nil
	}
	params, ok := readProcessPointer(h, uintptr(unsafe.Pointer(basic.PebBaseAddress))+unsafe.Offsetof(windows.PEB{}.ProcessParameters))
	if !ok || params == 0 {
		return nil
	}
	address, ok := readProcessPointer(h, params+unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.Environment))
	if !ok || address == 0 {
		return nil
	}
	size, ok := readProcessPointer(h, params+unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.EnvironmentSize))
	if !ok || size < 4 || size > 128<<10 || size%2 != 0 {
		return nil
	}
	block := make([]uint16, size/2)
	if !readProcessBytes(h, address, (*byte)(unsafe.Pointer(&block[0])), size) {
		clear(block)
		return nil
	}
	return block
}

func readProcessPointer(h windows.Handle, address uintptr) (uintptr, bool) {
	var value uintptr
	ok := readProcessBytes(h, address, (*byte)(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return value, ok
}

func readProcessBytes(h windows.Handle, address uintptr, out *byte, size uintptr) bool {
	var n uintptr
	return windows.ReadProcessMemory(h, address, out, size, &n) == nil && n == size
}

func desktopEnvironmentMatches(block []uint16, profile string) bool {
	seenProfile := false
	for len(block) != 0 {
		end := slices.Index(block, 0)
		if end < 0 {
			return false
		}
		if end == 0 {
			return seenProfile
		}
		field := block[:end]
		block = block[end+1:]
		keyEnd := slices.Index(field, '=')
		if keyEnd < 1 {
			continue
		}
		switch strings.ToUpper(windows.UTF16ToString(field[:keyEnd])) {
		case "NODE_OPTIONS", "NODE_PATH", "NODE_COMPILE_CACHE", "ELECTRON_RUN_AS_NODE", "ELECTRON_NO_ASAR",
			"ELECTRON_OVERRIDE_DIST_PATH", "ORCA_DEV_USER_DATA_PATH", "ORCA_E2E_USER_DATA_DIR", "ORCA_GENERATE_COMPILE_CACHE":
			return false
		case "ORCA_USER_DATA_PATH":
			if seenProfile || !platform.SamePath(windows.UTF16ToString(field[keyEnd+1:]), profile) {
				return false
			}
			seenProfile = true
		}
	}
	return false
}
