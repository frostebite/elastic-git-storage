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
	)
	cmd := &cobra.Command{
		Use:   "enable",
		Short: "Enable platform pointer envelopes in a repository or submodule",
		Long: `Configures the git filter driver (filter.lfs.process/clean/smudge),
installs the envelope-aware pre-push hook (chaining any existing hook), and
atomically converts existing tracked LFS pointer blobs in the index to
platform-lfs-pointer v1 envelopes in one commit without touching the working
tree.

Run from a repository root or pass --repo <path>. The same command works for
the main repository and for any submodule checkout.`,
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
			}
			res, err := repo.Enable(opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage enable: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("repo: %s\n", res.RepoRoot)
			fmt.Printf("binary: %s\n", res.BinaryPath)
			fmt.Printf("filter configured: %v\n", res.FilterConfigured)
			fmt.Printf("pre-push hook installed: %v\n", res.HookInstalled)
			if res.HookBackup != "" {
				fmt.Printf("previous hook preserved at: %s\n", res.HookBackup)
			}
			if res.Converted > 0 {
				fmt.Printf("converted %d tracked pointer blob(s) in commit %s\n", res.Converted, res.Commit)
				for _, f := range res.Files {
					fmt.Printf("  %s\n", f)
				}
			} else {
				fmt.Printf("no standard pointer blobs to convert (envelopes already present: %d, skipped: %d)\n",
					res.AlreadyEnvelope, res.Skipped)
			}
		},
	}
	cmd.Flags().StringVar(&repoPath, "repo", ".", "Repository or submodule path")
	cmd.Flags().StringVarP(&base, "basedir", "d", "", "Platform object store directory (also configures the transfer agent)")
	cmd.Flags().StringVarP(&push, "pushdir", "p", "", "Optional separate push store directory")
	cmd.Flags().StringVar(&compression, "compression", "none", "Store compression: none, zip, or lz4")
	cmd.Flags().BoolVar(&writeAll, "writeall", false, "Write uploads to all configured push destinations")
	cmd.Flags().StringVar(&binaryPath, "binary", "", "Path to elastic-git-storage binary to embed in filter/hook (defaults to current executable)")
	return cmd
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
