package main

import (
	"fmt"

	"github.com/restic/restic/internal/global"
	"github.com/restic/restic/internal/ui/progress"
	"github.com/spf13/cobra"
)

func newRepoParityCommand(globalOptions *global.Options)*cobra.Command{
	cmd:=&cobra.Command{
		Use:"repo-parity <audit|backfill>",
		Short:"Audit or backfill authenticated encrypted-pack parity",
		Long:"Audit indexed pack parity coverage, or create missing sidecars from verified existing ciphertext. Both actions take an exclusive repository lock. Existing sidecars and packs are never overwritten or deleted. Audit does not replace check --read-data.",
		GroupID:cmdGroupAdvanced,
		DisableAutoGenTag:true,
		Args:cobra.ExactArgs(1),
		RunE:func(cmd *cobra.Command,args []string)error{
			if args[0]!="audit"&&args[0]!="backfill"{return fmt.Errorf("expected audit or backfill")}
			opts:=*globalOptions
			if opts.NoLock{return fmt.Errorf("repo-parity requires an exclusive repository lock")}
			if opts.JSON{return fmt.Errorf("repo-parity does not yet support --json")}
			opts.PackParity=true
			opts.NoCache=true
			printer:=progress.NewTerminalPrinter(opts.JSON,opts.Verbosity,opts.Term)
			ctx,repo,unlock,err:=openWithExclusiveLock(cmd.Context(),opts,false,printer)
			if err!=nil{return err}
			defer unlock()
			if err:=repo.LoadIndex(ctx,printer);err!=nil{return err}
			stats,err:=repo.AuditPackParity(ctx,args[0]=="backfill",func(s string,a ...any){printer.P(s+"\n",a...)})
			printer.P("parity coverage: %d/%d indexed packs; added=%d missing=%d invalid=%d missing-pack=%d orphan=%d unindexed=%d\n",stats.Protected,stats.Indexed,stats.Added,stats.Missing,stats.Invalid,stats.MissingPack,stats.Orphan,stats.Unindexed)
			return err
		},
	}
	return cmd
}
