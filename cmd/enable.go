package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/sinbad/lfs-folderstore/repo"
	"github.com/spf13/cobra"
)

func enableCmd() *cobra.Command {
	var (
		repoPath    string
		base        string
		push        string
		compression string
		writeAll    bool
		binaryPath  string
		workspace   bool
		dryRun      bool
		jsonOutput  bool
		noConvert   bool
	)
	cmd := &cobra.Command{
		Use:   "enable",
		Short: "Enable platform pointer envelopes in a repository, submodule, or workspace",
		Long: `Configures the git filter driver (filter.lfs.process/clean/smudge),
installs the envelope-aware pre-push hook (chaining any existing hook), and
atomically converts existing tracked LFS pointer blobs in the index to
platform-lfs-pointer v2 envelopes in one commit without touching the working
tree.

Run from a repository root or pass --repo <path>. The same command works for
the main repository and for any submodule checkout. Pass --workspace to apply
to the main repository and every initialized submodule recursively; pass
--dry-run to inspect the per-repo plan without writing, --no-convert to
configure the filter and hook only, and --json for machine-readable output.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts := repo.EnableOptions{
				RepoPath:    repoPath,
				BinaryPath:  binaryPath,
				BaseDir:     base,
				PushDir:     push,
				Compression: compression,
				WriteAll:    writeAll,
				WriteAllSet: cmd.Flags().Changed("writeall"),
				DryRun:      dryRun,
				NoConvert:   noConvert,
			}
			if workspace {
				wres, err := repo.WorkspaceEnable(opts)
				if err != nil {
					fmt.Fprintf(os.Stderr, "elastic-git-storage enable --workspace: %v\n", err)
					os.Exit(1)
				}
				if jsonOutput {
					out, err := wres.JSON()
					if err != nil {
						fmt.Fprintf(os.Stderr, "elastic-git-storage enable --workspace: %v\n", err)
						os.Exit(1)
					}
					fmt.Println(out)
				} else {
					printWorkspaceEnableResult(wres)
				}
				if wres.Summary.Failed > 0 {
					os.Exit(1)
				}
				return
			}
			res, err := repo.Enable(opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage enable: %v\n", err)
				os.Exit(1)
			}
			if jsonOutput {
				out, err := res.JSON()
				if err != nil {
					fmt.Fprintf(os.Stderr, "elastic-git-storage enable: %v\n", err)
					os.Exit(1)
				}
				fmt.Println(out)
				return
			}
			printEnableResult(res)
		},
	}
	cmd.Flags().StringVar(&repoPath, "repo", ".", "Repository, submodule, or workspace path")
	cmd.Flags().StringVarP(&base, "basedir", "d", "", "Platform object store directory (also configures the transfer agent)")
	cmd.Flags().StringVarP(&push, "pushdir", "p", "", "Optional separate push store directory")
	cmd.Flags().StringVar(&compression, "compression", "none", "Store compression: none, zip, or lz4")
	cmd.Flags().BoolVar(&writeAll, "writeall", false, "Write uploads to all configured push destinations")
	cmd.Flags().StringVar(&binaryPath, "binary", "", "Path to elastic-git-storage binary to embed in filter/hook (defaults to current executable)")
	cmd.Flags().BoolVar(&workspace, "workspace", false, "Enable the main repository and every initialized submodule recursively")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report the plan without writing configuration, hooks, or commits")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit machine-readable JSON")
	cmd.Flags().BoolVar(&noConvert, "no-convert", false, "Configure filter and hook without converting tracked pointer blobs")
	return cmd
}

func printEnableResult(res repo.EnableResult) {
	prefix := ""
	if res.DryRun {
		prefix = "dry-run: "
	}
	fmt.Printf("%srepo: %s\n", prefix, res.RepoRoot)
	fmt.Printf("%sbinary: %s\n", prefix, res.BinaryPath)
	fmt.Printf("%sfilter configured: %v (changed: %v)\n", prefix, res.FilterConfigured, res.ConfigChanged)
	fmt.Printf("%spre-push hook installed: %v (changed: %v)\n", prefix, res.HookInstalled, res.HookChanged)
	if res.HookBackup != "" {
		fmt.Printf("%sprevious hook preserved at: %s\n", prefix, res.HookBackup)
	}
	switch {
	case res.NoConvert:
		fmt.Printf("%sconversion skipped (--no-convert)\n", prefix)
	case res.DryRun && res.Converted > 0:
		fmt.Printf("%swould convert %d tracked pointer blob(s) (envelopes already present: %d, skipped: %d)\n",
			prefix, res.Converted, res.AlreadyEnvelope, res.Skipped)
		for _, f := range res.Files {
			fmt.Printf("%s  %s\n", prefix, f)
		}
	case res.Converted > 0:
		fmt.Printf("%sconverted %d tracked pointer blob(s) in commit %s\n", prefix, res.Converted, res.Commit)
		for _, f := range res.Files {
			fmt.Printf("%s  %s\n", prefix, f)
		}
	default:
		fmt.Printf("%sno standard pointer blobs to convert (envelopes already present: %d, skipped: %d)\n",
			prefix, res.AlreadyEnvelope, res.Skipped)
	}
}

func printWorkspaceEnableResult(wres repo.WorkspaceEnableResult) {
	prefix := ""
	if wres.DryRun {
		prefix = "dry-run: "
	}
	fmt.Printf("%sworkspace: %s\n", prefix, wres.RepoRoot)
	for _, r := range wres.Repos {
		line := fmt.Sprintf("%s[%s] %s", prefix, strings.ToUpper(r.State), r.Path)
		if r.Result != nil {
			line += fmt.Sprintf(" (converted=%d already=%d skipped=%d configChanged=%v hookChanged=%v)",
				r.Result.Converted, r.Result.AlreadyEnvelope, r.Result.Skipped,
				r.Result.ConfigChanged, r.Result.HookChanged)
		}
		if r.Reason != "" {
			line += " - " + r.Reason
		}
		if r.Error != "" {
			line += " - " + r.Error
		}
		fmt.Println(line)
	}
	fmt.Printf("%ssummary: total=%d enabled=%d planned=%d unchanged=%d skipped=%d failed=%d\n",
		prefix, wres.Summary.Total, wres.Summary.Enabled, wres.Summary.Planned,
		wres.Summary.Unchanged, wres.Summary.Skipped, wres.Summary.Failed)
}

func validateCmd() *cobra.Command {
	var (
		repoPath   string
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:     "validate",
		Aliases: []string{"status"},
		Short:   "Validate platform pointer envelope setup and report status",
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			st, err := repo.Validate(repoPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage validate: %v\n", err)
				os.Exit(1)
			}
			if jsonOutput {
				out, err := st.JSON()
				if err != nil {
					fmt.Fprintf(os.Stderr, "elastic-git-storage validate: %v\n", err)
					os.Exit(1)
				}
				fmt.Println(out)
			} else {
				fmt.Printf("repo: %s\n", st.Repo)
				fmt.Printf("enabled: %v\n", st.Enabled)
				fmt.Printf("tracked LFS files: %d (envelope index blobs: %d, standard index blobs: %d)\n",
					st.TrackedLfsFiles, st.EnvelopeIndexBlobs, st.StandardIndexBlobs)
				fmt.Printf("worktree: hydrated %d, pointer %d, missing %d\n",
					st.HydratedWorktreeFiles, st.UnhydratedWorktreePointers, st.MissingWorktreeFiles)
				for _, r := range st.Results {
					fmt.Printf("[%s] %s\n", r.Status, r.Message)
				}
			}
			if hasFailures(st) {
				os.Exit(1)
			}
		},
	}
	cmd.Flags().StringVar(&repoPath, "repo", ".", "Repository or submodule path")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit machine-readable JSON")
	return cmd
}

func hasFailures(st repo.Status) bool {
	for _, r := range st.Results {
		if strings.EqualFold(r.Status, "FAIL") {
			return true
		}
	}
	return false
}

func hydrateCmd() *cobra.Command {
	var (
		repoPath string
		base     string
		push     string
		writeAll bool
		dryRun   bool
	)
	cmd := &cobra.Command{
		Use:   "hydrate",
		Short: "Download and materialize LFS-tracked files (standard or envelope pointers)",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			res, err := repo.Hydrate(repo.HydrateOptions{
				RepoPath: repoPath,
				BaseDir:  base,
				PushDir:  push,
				WriteAll: writeAll,
				DryRun:   dryRun,
				Logger: func(msg string) {
					fmt.Fprintf(os.Stderr, "elastic-git-storage hydrate: %s\n", msg)
				},
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage hydrate: %v\n", err)
				os.Exit(1)
			}
			prefix := ""
			if dryRun {
				prefix = "dry-run: "
			}
			fmt.Printf("%senumerated=%d already_hydrated=%d materialized=%d downloaded=%d present=%d would_download=%d would_materialize=%d skipped_non_pointer=%d missing_worktree=%d\n",
				prefix, res.Enumerated, res.AlreadyHydrated, res.Materialized,
				res.ObjectsDownloaded, res.ObjectsPresent, res.WouldDownload,
				res.WouldMaterialize, res.SkippedNonPointer, res.MissingWorktree)
		},
	}
	cmd.Flags().StringVar(&repoPath, "repo", ".", "Repository or submodule path")
	cmd.Flags().StringVarP(&base, "basedir", "d", "", "Platform pull store directory")
	cmd.Flags().StringVarP(&push, "pushdir", "p", "", "Optional separate push store directory")
	cmd.Flags().BoolVar(&writeAll, "writeall", false, "Write uploads to all configured push destinations")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would be downloaded/materialized without writing")
	return cmd
}

func prePushCmd() *cobra.Command {
	var (
		repoPath string
		base     string
		push     string
		writeAll bool
	)
	cmd := &cobra.Command{
		Use:   "pre-push",
		Short: "Upload platform envelope LFS objects for refs being pushed",
		Long: `Reads git pre-push stdin ref lines, scans the commits being pushed for
platform-lfs-pointer v1 envelope blobs, verifies the local objects, and uploads
them to the configured platform push store.`,
		Args: cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			res, err := repo.PrePush(repo.PrePushOptions{
				RepoPath: repoPath,
				BaseDir:  base,
				PushDir:  push,
				WriteAll: writeAll,
				Stdin:    os.Stdin,
				Logger: func(msg string) {
					fmt.Fprintf(os.Stderr, "elastic-git-storage pre-push: %s\n", msg)
				},
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage pre-push: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("refs=%d envelope_objects=%d uploaded=%d\n", res.Refs, res.EnvelopeObjects, res.Uploaded)
		},
	}
	cmd.Flags().StringVar(&repoPath, "repo", ".", "Repository or submodule path")
	cmd.Flags().StringVarP(&base, "basedir", "d", "", "Platform push store directory")
	cmd.Flags().StringVarP(&push, "pushdir", "p", "", "Optional separate push store directory")
	cmd.Flags().BoolVar(&writeAll, "writeall", false, "Write uploads to all configured push destinations")
	return cmd
}
