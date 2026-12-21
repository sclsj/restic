//go:build !darwin

package fsevents

import "fmt"

func ValidateSourceCoverage(_ []string) error {
	return fmt.Errorf("FSEvents source coverage is macOS-only")
}

func InspectDataVolume() (*DataCoverage, error) {
	return nil, fmt.Errorf("APFS Data volume is macOS-only")
}
