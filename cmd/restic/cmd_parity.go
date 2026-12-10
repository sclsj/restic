package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/restic/restic/internal/global"
	"github.com/restic/restic/internal/parity"
	"github.com/spf13/cobra"
)

type ParityOptions struct {
	DataShards   int
	ParityShards int
	SidecarExt   string
}

func newParityCommand(_ *global.Options) *cobra.Command {
	var opts ParityOptions

	cmd := &cobra.Command{
		Use:   "parity <generate|verify|repair> <file-or-dir>",
		Short: "Generate, verify, and repair Reed-Solomon + SHA-256 error-correction sidecars",
		Long: `
The "parity" command adds forward error correction (systematic Cauchy Reed-Solomon
over GF(2^8)) and cryptographic SHA-256 + CRC32C verification to restic pack files
or standalone archives, protecting long-lived cloud backups against bit-rot and
silent corruption on Box or OneDriveB.
`,
		GroupID:           cmdGroupAdvanced,
		DisableAutoGenTag: true,
		Args:              cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return runParityCommand(args[0], args[1], opts)
		},
	}

	f := cmd.Flags()
	f.IntVar(&opts.DataShards, "data-shards", parity.DefaultDataShards, "number of Reed-Solomon data shards per pack")
	f.IntVar(&opts.ParityShards, "parity-shards", parity.DefaultParityShards, "number of Reed-Solomon parity shards per pack (max recoverable corrupted shards)")
	f.StringVar(&opts.SidecarExt, "ext", ".fec.json", "filename suffix for parity sidecars")

	return cmd
}

func collectParityTargets(target, sidecarExt string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{target}, nil
	}
	var files []string
	err = filepath.WalkDir(target, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || strings.HasSuffix(p, sidecarExt) || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

func runParityCommand(action, target string, opts ParityOptions) error {
	files, err := collectParityTargets(target, opts.SidecarExt)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("parity: no files found under %q", target)
	}

	var failures int
	for _, fpath := range files {
		sidecarPath := fpath + opts.SidecarExt
		switch action {
		case "generate":
			raw, err := os.ReadFile(fpath)
			if err != nil {
				return err
			}
			sc, err := parity.GeneratePackSidecar(filepath.Base(fpath), raw, opts.DataShards, opts.ParityShards)
			if err != nil {
				return err
			}
			if err := parity.WriteSidecarFile(sidecarPath, sc); err != nil {
				return err
			}
			fmt.Printf("generated %s (%d data + %d parity shards, sha256=%s)\n",
				sidecarPath, sc.DataShards, sc.ParityShards, sc.PackSHA256[:12])

		case "verify":
			sc, err := parity.ReadSidecarFile(sidecarPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", fpath, err)
				failures++
				continue
			}
			raw, err := os.ReadFile(fpath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", fpath, err)
				failures++
				continue
			}
			res, err := parity.VerifyAndRepairPackDetailed(raw, sc)
			if err != nil {
				fmt.Fprintf(os.Stderr, "CORRUPT (unrecoverable) %s: %v\n", fpath, err)
				failures++
			} else if res.NeedsRepair {
				fmt.Fprintf(os.Stderr, "CORRUPT (repairable: %d shards %v, sizeMismatch=%v, digestMismatch=%v) %s\n",
					len(res.CorruptedShards), res.CorruptedShards, res.SizeMismatch, res.DigestMismatch, fpath)
				failures++
			} else {
				fmt.Printf("OK %s (sha256=%s)\n", fpath, sc.PackSHA256[:12])
			}

		case "repair":
			sc, err := parity.ReadSidecarFile(sidecarPath)
			if err != nil {
				return fmt.Errorf("repair %s: %w", fpath, err)
			}
			raw, err := os.ReadFile(fpath)
			if err != nil {
				return err
			}
			res, err := parity.VerifyAndRepairPackDetailed(raw, sc)
			if err != nil {
				return fmt.Errorf("repair %s: %w", fpath, err)
			}
			if !res.NeedsRepair {
				fmt.Printf("OK %s (no repair needed)\n", fpath)
				continue
			}
			tmp := fpath + ".repaired.tmp"
			if err := os.WriteFile(tmp, res.Repaired, 0600); err != nil {
				return err
			}
			if err := os.Rename(tmp, fpath); err != nil {
				return err
			}
			fmt.Printf("REPAIRED %s (%d corrupted shards %v, sizeMismatch=%v, digestMismatch=%v, sha256=%s)\n",
				fpath, len(res.CorruptedShards), res.CorruptedShards, res.SizeMismatch, res.DigestMismatch, sc.PackSHA256[:12])

		default:
			return fmt.Errorf("unknown parity action %q (expected generate|verify|repair)", action)
		}
	}

	if failures > 0 {
		return fmt.Errorf("parity verify reported %d failed file(s)", failures)
	}
	return nil
}
