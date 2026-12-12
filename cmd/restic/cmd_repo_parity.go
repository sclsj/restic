package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/restic/restic/internal/checker"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/global"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"github.com/restic/restic/internal/ui/progress"
	"github.com/spf13/cobra"
)

func newRepoParityCommand(globalOptions *global.Options)*cobra.Command{
	var apply bool
	var output string
	cmd:=&cobra.Command{
		Use:"repo-parity <audit|backfill|enable|gc|recover-pack> [pack-id]",
		Short:"Manage authenticated encrypted-pack parity",
		Long:"Audit, backfill or enable parity; preview orphan cleanup (use --apply to remove); or export verified reconstructed ciphertext (recover-pack PACK-ID --output PATH). All actions take an exclusive repository lock. Audit does not replace check --read-data.",
		GroupID:cmdGroupAdvanced,
		DisableAutoGenTag:true,
		Args:cobra.RangeArgs(1,2),
		RunE:func(cmd *cobra.Command,args []string)error{
			action:=args[0]
			if action=="recover-pack"{
				if len(args)!=2||output==""||apply{return fmt.Errorf("recover-pack requires a full pack ID and --output, without --apply")}
			}else{
				if len(args)!=1||output!=""||(apply&&action!="gc"){return fmt.Errorf("unexpected arguments or flags")}
				switch action{case "audit","backfill","enable","gc":default:return fmt.Errorf("unknown repo-parity action")}
			}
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
			report:=func(s string,a ...any){printer.P(s+"\n",a...)}
			switch action{
			case "recover-pack":
				id,err:=restic.ParseID(args[1]);if err!=nil||id.String()!=args[1]{return fmt.Errorf("full canonical pack SHA-256 required")}
				if _,err:=os.Lstat(output);err==nil{return fmt.Errorf("output already exists")}else if !os.IsNotExist(err){return err}
				raw,err:=repo.RecoverIndexedPack(ctx,id);if err!=nil{return err}
				if restic.Hash(raw)!=id{return fmt.Errorf("reconstructed ciphertext identity mismatch")}
				if err:=ctx.Err();err!=nil{return err}
				if err:=exportRecoveredPack(output,raw);err!=nil{return err}
				printer.P("exported verified ciphertext pack %v to %s (repository unchanged)\n",id,output)
				return nil
			case "gc":
				if err:=checkParityGCStructure(ctx,repo,printer);err!=nil{return err}
				n,err:=repo.CollectOrphanParity(ctx,apply,report)
				if apply{printer.P("orphan sidecars removed: %d\n",n)}else{printer.P("orphan candidates: %d (dry run; use --apply)\n",n)}
				return err
			}
			stats,err:=repo.AuditPackParity(ctx,action=="backfill",report)
			printer.P("parity coverage: %d/%d indexed packs; added=%d missing=%d invalid=%d missing-pack=%d orphan=%d unindexed=%d\n",stats.Protected,stats.Indexed,stats.Added,stats.Missing,stats.Invalid,stats.MissingPack,stats.Orphan,stats.Unindexed)
			if err!=nil{return err}
			if action=="enable"{
				if err:=repo.EnablePackParityPolicy(ctx);err!=nil{return err}
				printer.P("persistent pack parity enabled for this fork\n")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&apply,"apply",false,"actually remove validated orphan sidecars (gc only)")
	cmd.Flags().StringVar(&output,"output","","new local file for reconstructed ciphertext (recover-pack only)")
	return cmd
}

func checkParityGCStructure(ctx context.Context,repo *repository.Repository,printer restic.Printer)error{
	c:=checker.New(repo,false)
	if err:=c.LoadSnapshots(ctx,&data.SnapshotFilter{},nil);err!=nil{return err}
	bar:=printer.NewCounter("snapshots")
	defer bar.Done()
	ch:=make(chan error)
	go c.Structure(ctx,bar,ch)
	var first error
	for err:=range ch{if first==nil{first=err};printer.E("%v\n",err)}
	if err:=ctx.Err();err!=nil{return err}
	if first!=nil{return fmt.Errorf("refusing parity cleanup: snapshot structure check failed: %w",first)}
	return nil
}

// Publish a completed local ciphertext file without replacing any existing
// path. A crash may leave a private temporary file, never a partial final
// path. Hard-link publication deliberately fails on unsupported filesystems.
func exportRecoveredPack(path string,raw []byte)error{
	dir:=filepath.Dir(path)
	f,err:=os.CreateTemp(dir,".restic-recovered-*")
	if err!=nil{return err}
	defer os.Remove(f.Name())
	defer f.Close()
	n,err:=f.Write(raw)
	if err!=nil{return err}
	if n!=len(raw){return fmt.Errorf("short ciphertext write")}
	if err:=f.Sync();err!=nil{return err}
	if err:=f.Close();err!=nil{return err}
	return os.Link(f.Name(),path)
}
