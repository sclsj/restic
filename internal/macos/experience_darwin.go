//go:build darwin && cgo

package macos

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <stdlib.h>
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/pwr_mgt/IOPMLib.h>
#include <IOKit/ps/IOPowerSources.h>
#include <IOKit/ps/IOPSKeys.h>

static IOReturn acquireSleepAssertion(const char *reason, IOPMAssertionID *outID) {
	CFStringRef cfReason = CFStringCreateWithCString(kCFAllocatorDefault, reason, kCFStringEncodingUTF8);
	if (cfReason == NULL) {
		return kIOReturnNoMemory;
	}
	IOReturn res = IOPMAssertionCreateWithName(
		kIOPMAssertionTypePreventUserIdleSystemSleep,
		kIOPMAssertionLevelOn,
		cfReason,
		outID
	);
	CFRelease(cfReason);
	return res;
}

static void releaseSleepAssertion(IOPMAssertionID id) {
	IOPMAssertionRelease(id);
}

static int isRunningOnBatteryPower(void) {
	CFTypeRef info = IOPSCopyPowerSourcesInfo();
	if (info == NULL) {
		return 0;
	}
	CFStringRef powerSource = IOPSGetProvidingPowerSourceType(info);
	CFStringRef batteryKey = CFStringCreateWithCString(kCFAllocatorDefault, kIOPSBatteryPowerValue, kCFStringEncodingUTF8);
	int onBattery = 0;
	if (powerSource != NULL && batteryKey != NULL && CFStringCompare(powerSource, batteryKey, 0) == kCFCompareEqualTo) {
		onBattery = 1;
	}
	if (batteryKey != NULL) {
		CFRelease(batteryKey);
	}
	CFRelease(info);
	return onBattery;
}
*/
import "C"

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/pkg/xattr"
)

const (
	// SF_DATALESS marks iCloud Drive / FileProvider evicted placeholder files on APFS (macOS 12+).
	// Opening or reading a dataless file triggers an implicit cloud download unless skipped.
	sfDatalessFlag uint32 = 0x40000000

	// TimeMachineExcludeXattr is set by `tmutil addexclusion` and macOS apps (Xcode, Docker, Homebrew).
	TimeMachineExcludeXattr = "com.apple.metadata:com_apple_backup_excludeItem"
)

// SleepAssertion prevents macOS idle sleep while a long initial or incremental backup runs.
type SleepAssertion struct {
	id     C.IOPMAssertionID
	active bool
}

func PreventIdleSleep(reason string) (*SleepAssertion, error) {
	cs := C.CString(reason)
	defer C.free(unsafe.Pointer(cs))

	var id C.IOPMAssertionID
	if rc := C.acquireSleepAssertion(cs, &id); rc != C.kIOReturnSuccess {
		return nil, fmt.Errorf("macos: IOPMAssertionCreateWithName failed (code %d)", int(rc))
	}
	return &SleepAssertion{id: id, active: true}, nil
}

func (a *SleepAssertion) Release() {
	if a != nil && a.active {
		C.releaseSleepAssertion(a.id)
		a.active = false
	}
}

// IsOnBattery reports true when the Mac is unplugged and discharging on battery power.
func IsOnBattery() bool {
	return C.isRunningOnBatteryPower() == 1
}

// IsDatalessCloudPlaceholder checks st_flags for SF_DATALESS without materializing the file.
func IsDatalessCloudPlaceholder(path string) bool {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return false
	}
	return st.Flags&sfDatalessFlag != 0
}

// IsTimeMachineExcluded checks whether a path carries the macOS Time Machine exclusion xattr
// or matches system ephemeral paths (/private/var/vm, .Spotlight-V100, .fseventsd).
func IsTimeMachineExcluded(path string) bool {
	return IsTimeMachineExcludedAt(path,path)
}

// IsTimeMachineExcludedAt separates the logical path policy from xattrs on
// the actual backing filesystem (which may be a mounted APFS snapshot).
func IsTimeMachineExcludedAt(path, metadataPath string) bool {
	if IsTimeMachineExcludedByName(path) {
		return true
	}
	val, err := xattr.LGet(metadataPath, TimeMachineExcludeXattr)
	return err == nil && len(val) > 0
}

// IsTimeMachineExcludedByName applies only the logical path policy.
func IsTimeMachineExcludedByName(path string) bool {
	base := filepath.Base(path)
	switch base {
	case ".Spotlight-V100", ".fseventsd", ".Trashes", ".DocumentRevisions-V100", "MobileBackups":
		return true
	}
	clean := filepath.Clean(path)
	if strings.HasPrefix(clean, "/private/var/vm") || strings.HasPrefix(clean, "/System/Volumes/VM") {
		return true
	}
	return false
}

// LookupKeychainPassword retrieves the repository password from macOS Keychain via `security`.
func LookupKeychainPassword(service, account string) (string, error) {
	args := []string{"find-generic-password", "-s", service, "-w"}
	if account != "" {
		args = append(args, "-a", account)
	}
	cmd := exec.Command("/usr/bin/security", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("macos keychain lookup for service %q failed: %w (%s)", service, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

// CheckFullDiskAccess performs a non-destructive macOS 12 TCC Full Disk Access preflight check.
func CheckFullDiskAccess() (bool, string) {
	probePaths := []string{
		"/Library/Application Support/com.apple.TCC/TCC.db",
	}
	if home, err := os.UserHomeDir(); err == nil {
		probePaths = append(probePaths, filepath.Join(home, "Library", "Mail"))
	}
	for _, p := range probePaths {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			continue
		}
		f, err := os.Open(p)
		if err == nil {
			_ = f.Close()
			return true, ""
		}
		if os.IsPermission(err) {
			return false, "Full Disk Access is not granted for this binary. Enable it in System Preferences -> Security & Privacy -> Privacy -> Full Disk Access."
		}
	}
	return true, ""
}

// SendNotification delivers a native macOS Notification Center banner without
// requiring external dependencies. Errors are non-fatal (e.g. headless SSH/launchd).
func SendNotification(title, message string) error {
	clean := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `"`, `\"`)
		s = strings.ReplaceAll(s, "\n", " ")
		return s
	}
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, clean(message), clean(title))
	return exec.Command("/usr/bin/osascript", "-e", script).Run()
}

