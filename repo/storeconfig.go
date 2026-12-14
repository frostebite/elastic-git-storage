package repo

import (
	"fmt"
	"strings"
)

// StoreConfig is the resolved elastic-git-storage object store configuration
// for a repository.
type StoreConfig struct {
	PullDir  string
	PushDir  string
	WriteAll bool
	// TransferAgent is the configured lfs.standalonetransferagent name, if any.
	TransferAgent string
}

// ResolveStore resolves pull/push providers from explicit flags and the
// repository's git config. Explicit flag values take precedence over
// lfs.folderstore.* and lfs.customtransfer.<agent>.args.
func ResolveStore(repoRoot, baseDirFlag, pushDirFlag string, writeAllFlag bool) (StoreConfig, error) {
	cfg := StoreConfig{
		PullDir:  strings.TrimSpace(baseDirFlag),
		PushDir:  strings.TrimSpace(pushDirFlag),
		WriteAll: writeAllFlag,
	}

	agent := configGetValue(repoRoot, "lfs.standalonetransferagent", false)
	cfg.TransferAgent = agent

	if cfg.PullDir == "" {
		cfg.PullDir = strings.TrimSpace(configGetValue(repoRoot, "lfs.folderstore.pull", false))
	}
	if cfg.PullDir == "" {
		args := findCustomTransferArgs(repoRoot, agent)
		if args != "" {
			parsed := parseTransferArgs(args)
			cfg.PullDir = parsed.pullDir
			if cfg.PushDir == "" {
				cfg.PushDir = parsed.pushDir
			}
			if parsed.writeAll {
				cfg.WriteAll = true
			}
		}
	}

	if cfg.PushDir == "" {
		cfg.PushDir = strings.TrimSpace(configGetValue(repoRoot, "lfs.folderstore.push", false))
	}
	if cfg.PushDir == "" && cfg.PullDir == "" {
		// Try other likely transfer names even if standalonetransferagent is
		// unset (for example a repo configured through the Editor before
		// the agent key was written).
		args := findCustomTransferArgs(repoRoot, "")
		if args != "" {
			parsed := parseTransferArgs(args)
			cfg.PullDir = parsed.pullDir
			if cfg.PushDir == "" {
				cfg.PushDir = parsed.pushDir
			}
			if parsed.writeAll {
				cfg.WriteAll = true
			}
		}
	}
	if cfg.PushDir == "" {
		cfg.PushDir = cfg.PullDir
	}
	if !writeAllFlag && configGetBool(repoRoot, "lfs.folderstore.writeall", false) {
		cfg.WriteAll = true
	}
	if cfg.PullDir == "" {
		return cfg, fmt.Errorf("no elastic-git-storage pull store configured (set --basedir/lfs.folderstore.pull or lfs.customtransfer.<agent>.args)")
	}
	if cfg.PushDir == "" {
		cfg.PushDir = cfg.PullDir
	}
	return cfg, nil
}

func findCustomTransferArgs(repoRoot, agent string) string {
	var candidates []string
	if strings.TrimSpace(agent) != "" {
		candidates = append(candidates, strings.TrimSpace(agent))
	}
	candidates = append(candidates, "elastic-git-storage", "lfs-folder")
	seen := map[string]bool{}
	for _, name := range candidates {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if args := configGetValue(repoRoot, "lfs.customtransfer."+name+".args", false); strings.TrimSpace(args) != "" {
			return strings.TrimSpace(args)
		}
		// A path configured with no args has no store directory; keep
		// looking for another entry that does.
	}
	return ""
}

type parsedTransferArgs struct {
	pullDir  string
	pushDir  string
	writeAll bool
}

// parseTransferArgs parses the subset of elastic-git-storage custom transfer
// arguments needed to resolve the store directories. It understands the
// legacy form (-d "store" -p "push") and the Editor form
// (--pushdir "push" --compression=lz4 'store').
func parseTransferArgs(args string) parsedTransferArgs {
	tokens := splitShellWords(args)
	var out parsedTransferArgs
	var positional []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "-d" || tok == "--basedir":
			if i+1 < len(tokens) {
				i++
				out.pullDir = strings.TrimSpace(tokens[i])
			}
		case strings.HasPrefix(tok, "--basedir="):
			out.pullDir = strings.TrimSpace(strings.TrimPrefix(tok, "--basedir="))
		case tok == "-p" || tok == "--pushdir":
			if i+1 < len(tokens) {
				i++
				out.pushDir = strings.TrimSpace(tokens[i])
			}
		case strings.HasPrefix(tok, "--pushdir="):
			out.pushDir = strings.TrimSpace(strings.TrimPrefix(tok, "--pushdir="))
		case tok == "--writeall":
			out.writeAll = true
		case tok == "--useaction" || tok == "--pullmain" || tok == "--pushmain":
			// flags without values; ignored for store resolution
		case strings.HasPrefix(tok, "--compression="):
			// Editor form: --compression=lz4 <path> as a prefix to the
			// positional basedir. Keep the prefix attached to the next
			// positional so service.splitBaseDirs can parse it.
			if i+1 < len(tokens) {
				positional = append(positional, tok+" "+tokens[i+1])
				i++
			} else {
				positional = append(positional, tok)
			}
		case strings.HasPrefix(tok, "-"):
			// Unknown flag; skip (if it has no separate value, leave it).
		default:
			positional = append(positional, tok)
		}
	}
	if out.pullDir == "" && len(positional) > 0 {
		out.pullDir = positional[0]
	}
	return out
}

// splitShellWords splits an args string respecting single and double quotes.
// Backslashes outside quotes are preserved literally (important for Windows
// paths).
func splitShellWords(s string) []string {
	var tokens []string
	var cur strings.Builder
	inToken := false
	const (
		none = iota
		single
		double
	)
	quote := none
	flush := func() {
		if inToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch quote {
		case single:
			if c == '\'' {
				quote = none
			} else {
				cur.WriteByte(c)
			}
			inToken = true
		case double:
			if c == '"' {
				quote = none
			} else if c == '\\' && i+1 < len(s) && s[i+1] == '"' {
				i++
				cur.WriteByte('"')
			} else {
				cur.WriteByte(c)
			}
			inToken = true
		default:
			switch c {
			case '\'':
				quote = single
				inToken = true
			case '"':
				quote = double
				inToken = true
			case ' ', '\t', '\r', '\n':
				flush()
			default:
				cur.WriteByte(c)
				inToken = true
			}
		}
	}
	flush()
	return tokens
}
