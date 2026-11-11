# Releasing fzf-rex from one repository

The source, `Formula/fzf-rex.rb`, `.github/workflows/release.yml`, and GitHub
Release assets all live in `tru2dagame/fzf-rex`. No second tap repository is
needed. Release preparation is local; the workflow creates a draft for review.
The workflow never commits or pushes a Formula update.

## Local preparation

Use the exact Go version in `.go-version`. Normal development builds retain
their Go 1.22+ minimum; the release pin makes archive checksums reproducible.
The initial pin matches the locally tested Go 1.23.0 toolchain. Changing the
pin requires regenerating both archives and the Formula.

1. Set the stable `X.Y.Z` version in `cmd/fzf-rex/main.go`. The release tag must
   be `vX.Y.Z`; prerelease tags are not handled by this initial workflow.
2. Finish the source and README edits, then run:

   ```sh
   make test
   make release-prepare
   make release-check
   ruby -c Formula/fzf-rex.rb
   ```

3. Review the generated Formula, archives, and checksums. `dist/` is ignored by
   Git; the Formula, compiler pin, release helper, and workflow are source files
   for review. Re-run preparation after changing source, embedded shell code,
   packaged README content, or the release compiler.

For version 0.3.0, preparation writes:

```text
Formula/fzf-rex.rb
dist/v0.3.0/
  fzf-rex_0.3.0_darwin_arm64.tar.gz
  fzf-rex_0.3.0_darwin_amd64.tar.gz
  SHA256SUMS
```

Each archive contains only `fzf-rex` and `README.md`. The helper disables cgo
and VCS stamping, fixes architecture baselines, and normalizes archive
metadata. It uses the Go standard library and does not download Go modules or
a replacement compiler. `--check` rebuilds output under `dist/` and compares
the Formula without changing that file.

These local commands do not stage files, commit, create tags, configure a
remote, upload assets, install software, or publish a release.

## Tag workflow and draft review

After a candidate has been reviewed and separately authorized for GitHub
publication, commit the reviewed source and generated Formula, create its
version tag, and push that tag. Follow the repository's normal signing policy.
The workflow starts on `v[0-9]*` tags. It can also be run manually from Actions
with an existing tag; it does not create a tag.

The workflow runs these steps:

1. Check out that exact tag and install the compiler from `.go-version`.
2. Run the isolated Go/Zsh tests and `go vet`, then check Formula syntax.
3. Require the tag to match the version in `cmd/fzf-rex/main.go`, rebuild both
   archives, and require the regenerated Formula to match the tagged file exactly.
4. Upload the verified archives, `SHA256SUMS`, and Formula as an Actions
   artifact for review.
5. Recheck downloaded archive hashes in a separate job, then create a draft
   GitHub Release with those exact files and generated release notes.

Only the draft job has `contents: write`. The checkout does not retain Git
credentials. Actions are pinned to commit IDs. The draft job runs only in
`tru2dagame/fzf-rex`; a fork can build artifacts without creating this project's
release. The workflow uses the repository's `GITHUB_TOKEN`, with no separate
tap token or signing secret.

`gh release create --verify-tag` requires the existing remote tag. An existing
Release causes creation to fail; the workflow does not replace its assets or
move the tag. If a run fails after creating a draft, inspect that draft before
deciding how to retry. Published version URLs and bytes must stay unchanged.

## Publish before advertising the new Formula

Draft Release assets are not available through the public download URLs in
the Formula. Review the draft's files and notes, then publish it manually.
Publishing a Release does not install it on any Mac.

For the first release, publish the Release before asking another Mac to use
the remote installation commands. For later versions, prepare the candidate
Formula and tag on a release branch while the default branch keeps its last
published Formula. Publish the new Release, then merge the reviewed Formula
update into the default branch. This keeps `brew update` and `brew upgrade`
pointed at downloadable assets.

The current Formula uses ordinary GitHub Release download URLs. The standard
installation commands assume a public repository and release. A private
distribution needs its own authentication setup; this configuration does not
change repository visibility or publish anything by itself.

## Install and verify after publication

On a Mac with Homebrew and Rex, run:

```sh
brew tap tru2dagame/fzf-rex https://github.com/tru2dagame/fzf-rex.git
brew install tru2dagame/fzf-rex/fzf-rex
fzf-rex --rex-version
brew test tru2dagame/fzf-rex/fzf-rex
```

The explicit tap URL is needed because the repository is named `fzf-rex`,
without Homebrew's default `homebrew-` prefix. The Formula chooses Apple
Silicon or Intel automatically and installs a prebuilt binary. Its only
runtime package dependency is `fzf`; Go is used only for release preparation.

Try the binary without changing any shell configuration:

```sh
printf '%s\n' alpha beta | FZF_REX_MODE=popup FZF_REX_DEBUG=1 fzf-rex --cycle
```

For shell setup, follow the README's alias-first instructions. Existing
keyboard widgets and completion can opt in with `eval "$(fzf-rex --rex-zsh)"`
after their plugins load.

For an existing snapshot installation, use the one-time migration in the
README before installing from the release tap. Continue to verify shell
startup, real shortcut behavior, and any mobile-client behavior separately.

## References

- [Homebrew taps and explicit Git URLs](https://docs.brew.sh/Taps)
- [Homebrew architecture blocks](https://docs.brew.sh/Formula-Cookbook#handling-different-system-configurations)
- [GitHub workflow syntax](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax)
- [GitHub CLI release creation](https://cli.github.com/manual/gh_release_create)
- [Go reproducible builds](https://go.dev/blog/rebuild)
