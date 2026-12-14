package cmd

import (
	"fmt"
	"os"

	"github.com/sinbad/lfs-folderstore/filter"
	"github.com/spf13/cobra"
)

func filterProcessCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "filter-process",
		Short: "Git filter-process driver that envelopes LFS pointers",
		Long: `Runs a single git-lfs filter-process child and proxies the Git
filter-process protocol, converting standard LFS pointers emitted by clean to
the platform-lfs-pointer v1 envelope and converting envelope pointers back to
standard pointers before smudge. Non-pointer content and legacy standard
pointers pass through unchanged.`,
		Args: cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := filter.RunProxy(os.Stdin, os.Stdout, os.Stderr, ""); err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage filter-process: %v\n", err)
				os.Exit(1)
			}
		},
	}
}

func filterCleanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "filter-clean [pathname]",
		Short: "One-shot clean filter (standard pointer to platform envelope)",
		Args:  cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := filter.RewriteReader(os.Stdin, os.Stdout, filter.RewriteStandardToEnvelope); err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage filter-clean: %v\n", err)
				os.Exit(1)
			}
		},
	}
}

func filterSmudgeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "filter-smudge [pathname]",
		Short: "One-shot smudge filter (platform envelope to standard pointer)",
		Args:  cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if err := filter.RewriteReader(os.Stdin, os.Stdout, filter.RewriteEnvelopeToStandard); err != nil {
				fmt.Fprintf(os.Stderr, "elastic-git-storage filter-smudge: %v\n", err)
				os.Exit(1)
			}
		},
	}
}
