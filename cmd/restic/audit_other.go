//go:build !darwin

package main

import (
	"github.com/restic/restic/internal/global"
	"github.com/spf13/cobra"
)

func addAuditCommand(*cobra.Command, *global.Options) {}
