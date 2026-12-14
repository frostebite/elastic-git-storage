// Copyright © 2018 Steve Streeting
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package cmd

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/sinbad/lfs-folderstore/service"
	"github.com/sinbad/lfs-folderstore/util"
	"github.com/spf13/cobra"
)

var (
	baseDir      string
	pushDir      string
	useAction    bool // deprecated: enables both pull and push actions
	pullMain     bool
	pushMain     bool
	writeAll     bool
	printVersion bool
)

// RootCmd represents the base command when called without any subcommands
var RootCmd *cobra.Command

// Execute adds all child commands to the root command sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(-1)
	}
}

func init() {
	RootCmd = &cobra.Command{
		Use:   "elastic-git-storage",
		Short: "git-lfs custom transfer adapter to store all data in a folder",
		Long: `elastic-git-storage treats a simple folder, probably a shared one,
		as the remote store for all LFS object data. Upload and download functions
		are turned into simple file copies to destinations determined by the id
		of the object.`,
		Run: rootCommand,
	}

	RootCmd.Flags().StringVarP(&baseDir, "basedir", "d", "", "Base directory for all file operations")
	RootCmd.Flags().StringVarP(&pushDir, "pushdir", "p", "", "Optional base directory for uploads; defaults to basedir")
	RootCmd.Flags().BoolVar(&useAction, "useaction", false, "Also use LFS-provided actions for transfers (deprecated)")
	RootCmd.Flags().BoolVar(&pullMain, "pullmain", false, "Allow fallback pulling from main LFS remote")
	RootCmd.Flags().BoolVar(&pushMain, "pushmain", false, "Also push to main LFS remote")
	RootCmd.Flags().BoolVar(&writeAll, "writeall", false, "Write to all push destinations instead of stopping on first success")
	RootCmd.Flags().BoolVarP(&printVersion, "version", "", false, "Print version")
	RootCmd.SetUsageFunc(usageCommand)

	RootCmd.AddCommand(filterProcessCmd())
	RootCmd.AddCommand(filterCleanCmd())
	RootCmd.AddCommand(filterSmudgeCmd())
	RootCmd.AddCommand(enableCmd())
	RootCmd.AddCommand(validateCmd())
	RootCmd.AddCommand(hydrateCmd())
	RootCmd.AddCommand(prePushCmd())
}

func usageCommand(cmd *cobra.Command) error {
	usage := `
Usage:
  elastic-git-storage [options] <basedir>

Arguments:
  basedir      Base directory for the object store (required)

Options:
  --pushdir    Optional base directory for uploads; defaults to basedir
  --useaction  Also perform transfers using LFS-provided actions (deprecated)
  --pullmain   Allow fallback pulling from main LFS remote
  --pushmain   Also push to main LFS remote
  --writeall   Write to all push destinations instead of stopping on first success
  --version    Report the version number and exit

Subcommands:
  enable [--repo <path>] [--basedir <dir>] [--pushdir <dir>] [--compression none|zip|lz4] [--writeall]
         [--workspace] [--dry-run] [--json] [--no-convert]
       Configure platform pointer envelopes, install the pre-push hook, and
       convert tracked LFS pointer blobs in the index in one commit. --workspace
       walks the main repository and every initialized submodule recursively.
  hydrate [--repo <path>] [--basedir <dir>] [--pushdir <dir>] [--dry-run]
  validate [--repo <path>] [--json]    (alias: status)
  pre-push [--repo <path>]             (git pre-push hook entry point)
  filter-process                      (git filter.lfs.process driver)
  filter-clean [pathname]             (one-shot clean filter)
  filter-smudge [pathname]            (one-shot smudge filter)

Note:
  With no subcommand, this tool is called by git-lfs as documented in Custom Transfers:
  https://github.com/git-lfs/git-lfs/blob/master/docs/custom-transfers.md

  The arguments should be provided via gitconfig at lfs.customtransfer.<name>.args
`
	fmt.Fprint(os.Stderr, usage)
	return nil
}

func rootCommand(cmd *cobra.Command, args []string) {

	if printVersion {
		os.Stderr.WriteString(fmt.Sprintf("elastic-git-storage %v\n", Version))
		os.Exit(0)
	}

	// pull directory: flag > arg > git config
	pullDir := strings.TrimSpace(baseDir)
	if pullDir == "" && len(args) > 0 {
		pullDir = strings.TrimSpace(args[0])
	}
	if pullDir == "" {
		pullDir = strings.TrimSpace(getGitConfig("lfs.folderstore.pull"))
	}
	if pullDir == "" {
		os.Stderr.WriteString("Required: base directory (use --basedir or git config lfs.folderstore.pull)\n")
		cmd.Usage()
		os.Exit(1)
	}
	if !util.IsRclonePath(pullDir) && !strings.ContainsAny(pullDir, "|;") && !strings.Contains(pullDir, "--compression=") {
		stat, err := os.Stat(pullDir)
		if err != nil || !stat.IsDir() {
			os.Stderr.WriteString(fmt.Sprintf("%q does not exist or is not a directory", pullDir))
			cmd.Usage()
			os.Exit(3)
		}
	}

	// push directory: flag > git config > pullDir
	push := strings.TrimSpace(pushDir)
	if push == "" {
		push = strings.TrimSpace(getGitConfig("lfs.folderstore.push"))
	}
	if push == "" {
		push = pullDir
	}
	if !util.IsRclonePath(push) && !strings.ContainsAny(push, "|;") && !strings.Contains(push, "--compression=") {
		stat, err := os.Stat(push)
		if err != nil || !stat.IsDir() {
			os.Stderr.WriteString(fmt.Sprintf("%q does not exist or is not a directory", push))
			cmd.Usage()
			os.Exit(3)
		}
	}

	// action flags: command line overrides config
	if useAction {
		pullMain = true
		pushMain = true
	} else {
		if !pullMain {
			if b, ok := getGitConfigBool("lfs.folderstore.pullmain"); ok {
				pullMain = b
			}
		}
		if !pushMain {
			if b, ok := getGitConfigBool("lfs.folderstore.pushmain"); ok {
				pushMain = b
			}
		}
		if !writeAll {
			if b, ok := getGitConfigBool("lfs.folderstore.writeall"); ok {
				writeAll = b
			}
		}
	}

	service.Serve(pullDir, push, pullMain, pushMain, writeAll, os.Stdin, os.Stdout, os.Stderr)
}

func getGitConfig(key string) string {
	cmd := util.NewCmd("git", "config", "--get", key)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func getGitConfigBool(key string) (bool, bool) {
	cmd := util.NewCmd("git", "config", "--bool", "--get", key)
	out, err := cmd.Output()
	if err != nil {
		return false, false
	}
	b, err := strconv.ParseBool(strings.TrimSpace(string(out)))
	if err != nil {
		return false, false
	}
	return b, true
}
