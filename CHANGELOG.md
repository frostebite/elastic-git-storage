# Changelog

## [Unreleased]

### Fixed
- Envelope v2 (`platform-lfs-pointer v2`, `oid-sha256 <hex>`, `size <bytes>`) avoids GitHub's content-based LFS pointer detector, which matched the literal `oid sha256:` line in v1 envelopes and rejected pushes with `GH008` on repositories with an active GitHub LFS hook; legacy v1 envelopes remain readable

### Added
- Platform-native pointer envelope (`platform-lfs-pointer v2`, legacy v1 readable) support: `enable` one-command per-repo/submodule setup (filter driver, chained envelope-aware pre-push hook, atomic index-only pointer conversion commit), `validate`/`status`, `hydrate`, and `pre-push` upload of envelope objects
- Workspace-wide `enable --workspace [--dry-run] [--json]` recursively enabling the main repository and every initialized submodule (skipping uninitialized/empty gitlinks, reporting per-repository plan/result, idempotent), plus `enable --no-convert` for bootstrap configuration of filter/hook without a conversion commit
- Unity Editor Platform Pointer Envelope section **Enable Workspace** action
- `filter-process` long-running Go filter driver proxying `git-lfs filter-process` (clean standard pointer -> envelope, smudge envelope -> standard pointer; legacy standard pointers and non-pointer content pass through) plus one-shot `filter-clean`/`filter-smudge`
- Unity Editor package (`com.frostebite.elastic-git-storage`) with EditorWindow for binary management, git configuration, and validation, including the Platform Pointer Envelope enable/validate section
- Cross-platform CI builds (Windows amd64, Linux amd64, macOS amd64, macOS arm64)
- Auto-download of platform-specific binary from GitHub Releases
