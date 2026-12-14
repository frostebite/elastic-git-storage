<img width="1536" height="1024" alt="image" src="https://github.com/user-attachments/assets/a3d23132-f275-4843-9ade-f3a6decd4f88" />



# elastic-git-storage
A git-lfs plugin that allows you to conveniently use any popular storage providers (Google Drive, AWS, Azure, local drive) alongside normal git providers like GitHub by storing "LFS" large files in a configurable storage location
 - Store any of your LFS files in any storage provider rclone supports https://rclone.org/overview/
 - Whether you're a big team or a small team, the flexibility and unbeatable prices this flexibility enables can liberate your projects from costly providers.
 - Great for game development or any project that uses large files.


> Forked from [lfs-folderstore](https://github.com/sinbad/lfs-folderstore) by Steve Streeting.

## Install Unity Package

The easiest way to get started is via the Unity Package Manager. The package includes an Editor window that downloads the binary, configures git, and validates your setup — no command line required.

### Install via Package Manager

1. Open Unity and go to **Window > Package Manager**
2. Click the **+** button and select **Add package from git URL...**
3. Enter:
   ```
   https://github.com/frostebite/elastic-git-storage.git
   ```
4. Click **Add**

To pin a specific version, append a tag:
```
https://github.com/frostebite/elastic-git-storage.git#v0.0.7
```

### Using the Editor Window

Open **Window > elastic-git-storage** to access the setup tool.

The window has these sections:

- **Status** — Shows whether the binary is installed, its version, and your platform
- **Install / Update Binary** — Click **Check Latest** then **Download & Install** to fetch the correct binary for your OS directly from GitHub Releases
- **Git Configuration** — View current config, set your storage path, choose compression, and toggle advanced options. Click **Apply Configuration** to write all git config entries automatically
- **Platform Pointer Envelope** — Click **Enable Repo** for one repository/submodule, or **Enable Workspace** to run `enable --workspace` across the main repository and every initialized submodule recursively (filter driver, chained pre-push hook, and index-only conversion commit per repository). **Validate Setup** calls `elastic-git-storage validate --json` and shows the results
- **Validation** — Click **Validate** to check that your binary, paths, and git config are all correct

### Quick Setup (3 clicks)

1. Open **Window > elastic-git-storage**
2. Click **Check Latest**, then **Download & Install** (binary is downloaded and placed automatically)
3. Set your **Storage Path** (the folder where LFS objects will be stored), then click **Apply Configuration**

You're done. Git LFS will now use elastic-git-storage for all large file transfers.

---

## Platform-native pointer envelope (one-command adoption)

GitHub's server-side pre-receive hook scans newly pushed blobs for LFS
pointer payloads and rejects pushes whose objects are not in GitHub's LFS
store (`GH008`). When LFS objects live in the platform store, GitHub never has
them. The detector is content-based: it matches the literal `oid sha256:`
line regardless of the pointer's first line, so the legacy v1 envelope was
still rejected on repositories with an active GitHub LFS hook.

`elastic-git-storage` stores tracked LFS pointers in a platform-native
envelope instead:

```
platform-lfs-pointer v2
oid-sha256 <64 hex>
size <bytes>
```

GitHub's pointer detector does not classify this envelope as a Git LFS
pointer, while git-lfs and this tool can still read and materialize the
object. The oid/size payload and any extension lines are preserved losslessly.
Legacy `platform-lfs-pointer v1` envelopes and standard pointers remain
readable forever; non-pointer content passes through unchanged.

### Enable in one command

Run from a repository root (or pass `--repo`). The same command works for the
main repository and for any submodule checkout. To adopt the whole workspace in
one command — the main repository plus every initialized submodule recursively,
skipping uninitialized/empty gitlinks — use `--workspace`:

```bash
elastic-git-storage enable --repo <repo-or-submodule-path>
elastic-git-storage enable --workspace --repo <workspace-root>
```

`--workspace` reports a per-repository plan/result (workspace, enabled, planned,
unchanged, skipped, failed) and exits 1 if any repository fails. Combine it with
`--dry-run` to inspect the plan without writing configuration, hooks, or commits
and `--json` for machine-readable output:

```bash
elastic-git-storage enable --workspace --dry-run
elastic-git-storage enable --workspace --json
```

`--no-convert` configures the filter driver and pre-push hook only, without
creating a conversion commit. Use it for bootstrap/checkout automation where
tracked pointers should be converted by an explicit rollout rather than on every
checkout.

If the platform transfer agent is not configured yet, include the store
directory in the same command:

```bash
elastic-git-storage enable --repo <path> --basedir "GameLfsWebDav:"
elastic-git-storage enable --repo <path> --basedir "D:/LFS/Store" --pushdir "D:/LFS/Push" --compression lz4 --writeall
```

`enable` does all of the following:

1. Writes the per-repo git filter settings:
   `filter.lfs.process` -> `<binary> filter-process`,
   `filter.lfs.clean` -> `<binary> filter-clean -- %f`,
   `filter.lfs.smudge` -> `<binary> filter-smudge -- %f`,
   `filter.lfs.required=true`, and the marker
   `elasticgitstorage.pointerformat=envelope`. Existing `.gitattributes`
   patterns (`filter=lfs`) work unchanged in any repo.
2. Installs an envelope-aware `pre-push` hook in the repository's hooks
   directory. Any existing pre-push hook is preserved and chained; the new hook
   scans pushed commits for envelope pointers and uploads their objects to the
   platform push store (verifying size and SHA-256 first).
3. Converts existing tracked LFS pointer blobs in the index from standard
   pointers to envelopes and commits that conversion as one commit
   (`chore(lfs): convert tracked LFS pointers to platform envelope format`).
   The working tree is not modified; with the filter active, `git status` stays
   clean. The operation is idempotent, and it refuses to run if the index
   already has unrelated staged changes or unmerged entries.

If `--basedir` is supplied, `enable` also configures
`lfs.standalonetransferagent=elastic-git-storage` and the custom-transfer
path/args, and sets `lfs.url`/`lfs.endpoint` to `invalid://localhost:0` so
objects are never sent to GitHub LFS. If `--basedir` is omitted, existing
transfer-agent settings are preserved.

### Filter driver behavior

- `filter-process` is a long-running Git filter-process driver in Go. It starts
  one `git-lfs filter-process` child and proxies the filter protocol. On clean,
  a standard pointer emitted by git-lfs is rewritten to
  `platform-lfs-pointer v2`; on smudge, an envelope pointer is rewritten back
  to a standard pointer before git-lfs materializes the object. Legacy v1
  envelopes are also accepted on smudge and pass through unchanged by the
  clean rewrite until the file is next modified. Legacy standard
  pointers, envelope pointers on the wrong direction, and non-pointer content
  pass through unchanged. Large non-pointer content is streamed without
  buffering.
- `filter-clean [pathname]` and `filter-smudge [pathname]` are one-shot
  equivalents for tooling and fallback configuration.

### Hydrate, validate, and update existing checkouts

```bash
# Download missing objects and materialize all tracked LFS files
# (recognises both standard pointers and envelopes; verifies size+SHA-256)
elastic-git-storage hydrate --repo <path> [--basedir <store>] [--dry-run]

# Show setup status and counts (enabled, hook, store, envelope vs standard
# index blobs, hydrated/unhydrated worktree files); exit 1 on FAIL
elastic-git-storage validate --repo <path> [--json]
# status is an alias for validate

# Pre-push uploader (normally invoked by the installed hook)
elastic-git-storage pre-push --repo <path>
```

Repositories that have not run `enable` keep their existing `git lfs`
behavior. `enable` and `hydrate` can be run on a main repo or any submodule;
`validate --json` is the machine-readable surface consumed by the Unity Editor
window's **Platform Pointer Envelope** section.

### Follow-up wiring for CI

The tool-side capability is self-contained. CI and workspace bootstrap
automation should capability-check the installed binary (`--help` contains
`filter-process`/`hydrate`) and fall back to the legacy `git lfs` filter when an
older binary is present. When the capable binary is available, call
`elastic-git-storage enable --workspace --repo <checkout> --no-convert` (or
`enable --repo <checkout> --no-convert` per checkout) to write the envelope
filter driver and chained pre-push hook without creating a conversion commit.
Run `hydrate` after checkout; explicit conversion rollout uses
`enable --workspace` (optionally `--dry-run` first) on clean checkouts. See the
follow-up anchors in the repository handoff/finding rather than duplicating git
filter setup in workflow YAML.

---

## Batteries included
Fast and easy to setup.

## What is it?

a [Custom Transfer
Agent](https://github.com/git-lfs/git-lfs/blob/master/docs/custom-transfers.md)
for [Git LFS](https://git-lfs.github.com/) which allows you to use a plain
folder, scripted push/pull or any RClone storage as the remote storage location for all your large media files.

## Why?

Let's say you use Git, but you don't use any fancy hosting solution. You just
use a plain Git repo on a server somewhere, perhaps using SSH so you don't even
need a web server. It's simple and great.

But how do you use Git LFS? It usually wants a server to expose API endpoints.
Sure you could use one of the [big](https://bitbucket.org) [hosting](https://github.com)
[providers](https://gitlab.com), but that makes everything more complicated.

Maybe you already have plenty of storage sitting on a NAS somewhere, or via
Dropbox, Google Drive etc, which you can share with your colleagues. Why not just
use that?

So that's what this adapter does. When enabled, all LFS uploads and downloads
are simply translated into file copies to/from a folder that's visible to your
system already. Put your media on a shared folder, or on a synced folder like
Dropbox, or Synology Cloud Drive etc.

## How to use

### Prerequisites

You need to be running Git LFS version 2.3.0 or later.

### Download & install

> **Tip:** If you installed as a Unity Package, the Editor window handles binary installation automatically. The steps below are for manual setups.

You will need `elastic-git-storage[.exe]` to be on your system path somewhere.

Either download and extract the [latest
release](https://github.com/frostebite/elastic-git-storage/releases) for your platform, or build it from
source using the standard `go build`.

### Configure a fresh repo

Starting a new repository is the easiest case.

* Initialise your repository as usual with `git init` and `git lfs track *.png` etc
* Create some commits with LFS binaries
* Add your plain git remote using `git remote add origin <url>`
* Run these commands to configure your LFS folder:
  * `git config --add lfs.customtransfer.elastic-git-storage.path elastic-git-storage`
  * `git config --add lfs.customtransfer.elastic-git-storage.args "C:/path/to/your/folder"`
  * `git config --add lfs.standalonetransferagent elastic-git-storage`
* `git push origin master` will now copy any media to that folder

A few things to note:

* As shown, if on Windows, use forward slashes for path separators
* If you have spaces in your path, add **additional single quotes** around the path
    * e.g. `git config --add lfs.customtransfer.elastic-git-storage.args "'C:/path with spaces/folder'"`
* The `standalonetransferagent` forced Git LFS to use the folder agent for all
  pushes and pulls. If you want to use another remote which uses the standard
  LFS API, you should see the next section.

### Configure an existing repo

If you already have a Git LFS repository pushing to a standard LFS server, and
you want to either move to a folder, or replicate, it's a little more complicated.

* Create a new remote using `git remote add folderremote <url>`. Do this even if you want to keep the git repo at the same URL as currently.
* Run these commands to configure the folder store:
  * `git config --add lfs.customtransfer.elastic-git-storage.path elastic-git-storage`
  * `git config --add lfs.customtransfer.elastic-git-storage.args "C:/path/to/your/folder"`
  * `git config --add lfs.<url>.standalonetransferagent elastic-git-storage` - important: use the new Git repo URL
* `git push folderremote master ...` - important: list all branches you wish to keep LFS content for. Only LFS content which is reachable from the branches you list (at any version) will be copied to the remote

### Cloning a repo

There is one downside to this 'simple' approach to LFS storage - on cloning a
repository, git-lfs can't know how to fetch the LFS content, until you configure
things again using `git config`. That's the nature of the fact that you're using
a simple Git remote with no LFS API to expose this information.

It's not that hard to resolve though, you just need a couple of extra steps
when you clone fresh. Here's the sequence:

* `git clone <url> <folder>`
    * this will work for the git data, but will report "Error downloading object" when trying to get LFS data
* `cd <folder>` - to enter your newly cloned repo
* Configure as with a new repo:
  * `git config --add lfs.customtransfer.elastic-git-storage.path elastic-git-storage`
  * `git config --add lfs.customtransfer.elastic-git-storage.args "C:/path/to/your/folder"`
  * `git config --add lfs.standalonetransferagent elastic-git-storage`
* `git reset --hard master`
  * This will sort out the LFS files in your checkout and copy the content from the now-configured shared folder

### Command-line usage and flag precedence

You can run the binary directly (Git LFS does this under the hood). Flags mirror the tool's usage output:

```
Usage:
  elastic-git-storage [options] <basedir>

Arguments:
  basedir      Base directory for the object store (required unless provided via config)

Options:
  --basedir, -d   Base directory for downloads; overrides positional arg and git config
  --pushdir, -p   Optional base directory for uploads; defaults to basedir if omitted
  --useaction     Also perform transfers using LFS-provided actions (deprecated)
  --pullmain      Allow fallback pulling from main LFS remote
  --pushmain      Also push to main LFS remote
  --version       Report the version number and exit

Notes:
  - Pull path precedence: --basedir flag > positional argument > git config lfs.folderstore.pull
  - Push path precedence: --pushdir flag > git config lfs.folderstore.push > resolved pull path
  - Main-remote fallbacks: flags override git config lfs.folderstore.pullmain / lfs.folderstore.pushmain
  - Custom transfer arguments are normally set via git config at lfs.customtransfer.<name>.args

Subcommands:
  enable [--repo <path>] [--basedir <dir>] [--pushdir <dir>] [--compression none|zip|lz4] [--writeall]
         [--workspace] [--dry-run] [--json] [--no-convert]
  hydrate [--repo <path>] [--basedir <dir>] [--pushdir <dir>] [--dry-run]
  validate [--repo <path>] [--json]    (alias: status)
  pre-push [--repo <path>]             (git pre-push hook entry point)
  filter-process                      (git filter.lfs.process driver)
  filter-clean [pathname]             (one-shot clean filter)
  filter-smudge [pathname]            (one-shot smudge filter)
```

## Notes

* The shared folder is, to git, still a "remote" and so separate from clones. It
  only interacts with it during `fetch`, `pull` and `push`.
* Copies are used in all cases, even if you're using Dropbox, Google Drive etc
  as your folder store. While hard links are possible and would save space, for
  integrity reasons (no copy-on-write) I've kept things simple.
* It's entirely up to you whether you use different folder paths per project, or
  share one between many projects. In the former case, it's easier to reclaim
  space by deleting a specific project, in the latter case you can save space if
  you have common files between projects (they'll have the same hash)

## Advanced capabilities

These features extend the basic folder store and can be combined as needed.

### Multiple storage locations
Provide several folder paths separated by semicolons in the configuration argument. Each
location is searched in order until the object is found.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args \
  "D:/fast-cache;/mnt/slow-storage"
```

### Scripted transfers
Prefix a location with `|` to run a shell script instead of using a directory. The script
receives environment variables such as `OID`, `DEST` (for pulls), `FROM` (for pushes) and
`SIZE`, allowing custom transfer logic and prioritisation.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args "|./transfer.sh;/mnt/storage"
```

`transfer.sh` can read `$OID` to locate the object and copy it to `$DEST` or from `$FROM`.

### Configurable compression
Compression is not automatic. Specify the desired compression for each storage
location via Git config. Supported formats are `zip`, `lz4`, or `none`.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args "--compression=zip /mnt/storage"
```

Objects will be compressed on upload and decompressed on download according to the
configured mode.

### rclone integration
Paths prefixed with an [rclone](https://rclone.org) alias (e.g. `remote:path`) are resolved
via `rclone`, enabling uploads to or downloads from any backend that rclone supports.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args "remote:bucket/path"
```

### Mirroring to a main LFS server
Use the `--pullmain` flag to fall back to the standard LFS server for downloads. Combine
with `--pushmain` to mirror uploads there too. The older `--useaction` flag still enables
both for backwards compatibility.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args \
  "--pullmain --pushmain /mnt/lfs-folder"
```

### Separate upload destinations
Override the upload location separately from downloads with the `--pushdir` flag, which
may point to another folder or rclone remote.

```bash
git config --add lfs.customtransfer.elastic-git-storage.args \
  "--pushdir /mnt/upload /mnt/download"
```

### Git configuration
Base directories and main-remote options may also be configured via git config keys
`lfs.folderstore.pull`, `lfs.folderstore.push`, `lfs.folderstore.pullmain` and
`lfs.folderstore.pushmain` which can be set globally or per-repo.

```bash
git config --global lfs.folderstore.pull /mnt/storage
git config --global lfs.folderstore.push /mnt/uploads
git config --global lfs.folderstore.pullmain true
git config --global lfs.folderstore.pushmain true
```

These settings remove the need to pass arguments in `lfs.customtransfer.elastic-git-storage.args`.

## License

This project is licensed under the [MIT License](LICENSE).
