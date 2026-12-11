//go:build !darwin || !cgo

package macos

import "errors"

type SleepAssertion struct{}

func PreventIdleSleep(_ string) (*SleepAssertion, error) { return &SleepAssertion{}, nil }
func (a *SleepAssertion) Release()                       {}
func IsOnBattery() bool                                  { return false }
func IsDatalessCloudPlaceholder(_ string) bool           { return false }
func IsTimeMachineExcluded(_ string) bool                { return false }
func IsTimeMachineExcludedAt(_, _ string) bool           { return false }
func LookupKeychainPassword(_, _ string) (string, error) {
	return "", errors.New("macOS Keychain is only supported on darwin with cgo")
}
func CheckFullDiskAccess() (bool, string) { return true, "" }
func SendNotification(_, _ string) error  { return nil }

