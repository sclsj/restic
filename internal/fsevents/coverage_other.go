//go:build !darwin

package fsevents

import "fmt"

func ValidateSourceCoverage(_ []string) error {return fmt.Errorf("FSEvents source coverage is macOS-only")}
