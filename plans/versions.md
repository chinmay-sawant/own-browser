# Own Browser / Reference - Dependency versions

[Return to the implementation checklist](01-first-window.md)

## Published baseline

Snapshot taken 2026-12-25. Use the latest stable version tags reachable from the respective `master` branches for the three renderer repositories. Ekuma and Ebitengine use `main`. Refresh this table when starting phase 1 and again before adding Ekuma. Record the versions actually selected in the gate in [phase 1](01-first-window.md).

| Go module under `github.com/` | **Stable tag to try first** | Commit at tag | Default branch at review |
|---|---|---|---|
| `chinmay-sawant/ownframe` | [**v0.0.17**](https://github.com/chinmay-sawant/ownframe/tree/v0.0.17) | `c81d2044d79a` | [master](https://github.com/chinmay-sawant/ownframe/compare/v0.0.17...017a93e9e701d91ecbefdd25fab7cc8d2664d218) · `017a93e9e701` · 9 commits ahead |
| `chinmay-sawant/blinkless` | [**v0.2.2**](https://github.com/chinmay-sawant/blinkless/tree/v0.2.2) | `6297220baee5` | [master](https://github.com/chinmay-sawant/blinkless/compare/v0.2.2...8c4f78d0c624692b22f6ef90f2efa6bbf0207ce4) · `8c4f78d0c624` · 6 ahead |
| `chinmay-sawant/skialess` | [**v0.2.0**](https://github.com/chinmay-sawant/skialess/tree/v0.2.0) | `ddcbdfcc2148` | [master](https://github.com/chinmay-sawant/skialess/compare/v0.2.0...96308fe0575c6475d6a2ab1444490fbd24546eed) · `96308fe0575c` · 11 ahead |
| `chinmay-sawant/skialess/ebiten` | [**v0.2.0**](https://github.com/chinmay-sawant/skialess/blob/e3e0c6123bf681ca195f8febf61ebfd2dbf387e0/ebiten/go.mod) | `e3e0c6123bf6` | `master` · `96308fe0575c` · 9 ahead |
| `hajimehoshi/ebiten/v2` | [**v2.10.7**](https://github.com/hajimehoshi/ebiten/tree/v2.10.7) | `a6099c92519d` | `main` · compare with the renderer's v2.10.6 |
| `hajimehoshi/ekuma` | [**v0.6.1**](https://github.com/hajimehoshi/ekuma/tree/v0.6.1) | `f60e914b96ed` | `main` · `46c9e2ec1a0f` · add in phase 4 |

The Skialess adapter is a separate Go module. Its Git tag is `ebiten/v0.2.0`, its Go module version is `v0.2.0`, and its tagged commit differs from the root release. Ekuma's `v0.7.0-alpha` is a prerelease. The [v0.6.1 module](https://github.com/hajimehoshi/ekuma/blob/v0.6.1/go.mod) requires **Go 1.27**. Start with a supported Go 1.27 patch or newer for the combined build. The renderer modules declare Go 1.26.12.

## What changes between tags and branch tips

[OwnFrame v0.0.17](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/go.mod) requests Blinkless v0.2.1, both Skialess modules at v0.1.0 and Ebitengine v2.10.6. The [tagged adapter](https://github.com/chinmay-sawant/skialess/blob/e3e0c6123bf681ca195f8febf61ebfd2dbf387e0/ebiten/go.mod) requests Blinkless v0.2.2 and Skialess v0.2.0. Test the newest stable combination first. Upstream publication alone does not prove the combination compiles or draws correctly.

[OwnFrame's reviewed master revision](https://github.com/chinmay-sawant/ownframe/blob/017a93e9e701d91ecbefdd25fab7cc8d2664d218/go.mod) instead selects the following versions.

| Module | Version in that revision |
|---|---|
| Blinkless | `v0.2.3-0.20261224171736-8c4f78d0c624` |
| Skialess and Skialess/ebiten | `v0.2.1-0.20261224172041-96308fe0575c` |
| Ebitengine | `v2.10.6` |

If the stable combination fails, reproduce with OwnFrame's declared graph in an isolated copy. Change one dependency group at a time, keeping both Skialess modules together. Compare the failing fixture with the exact reviewed master revision if needed. Record any proposed exception, failing symbol or changed picture and its upstream resolution. Do not silently substitute a floating branch for a published tag.

<a id="refresh"></a>
## Refresh and reproduce

Run these from a shell with Git and GitHub CLI access. List stable root tags and adapter tags separately, then check ancestry. A comparison with `behind_by` greater than zero means some commits from the selected tag are absent from the branch.

```sh
for repo in chinmay-sawant/ownframe chinmay-sawant/blinkless \
            chinmay-sawant/skialess hajimehoshi/ebiten hajimehoshi/ekuma
do
  printf '\n%s\n' "$repo"
  git ls-remote --symref "https://github.com/$repo.git" HEAD
  git ls-remote --tags --refs "https://github.com/$repo.git" |
    awk '$2 ~ /^refs\/tags\/v[0-9]+\.[0-9]+\.[0-9]+$/ {print $2}' |
    sort -V | tail -1
done
git ls-remote --tags --refs https://github.com/chinmay-sawant/skialess.git |
  awk '$2 ~ /^refs\/tags\/ebiten\/v[0-9]+\.[0-9]+\.[0-9]+$/ {print $2}' |
  sort -V | tail -1

for comparison in ownframe/compare/v0.0.17...master \
                  blinkless/compare/v0.2.2...master \
                  skialess/compare/v0.2.0...master \
                  skialess/compare/ebiten/v0.2.0...master
do
  gh api "repos/chinmay-sawant/$comparison" \
    --jq '[.base_commit.sha,.status,.ahead_by,.behind_by] | @tsv'
done
```

Replace the comparison versions if the first commands find newer tags. Git may print an annotated tag object's ID. Use the peeled commit from the comparison or the `^{}` entry from `git ls-remote --tags` for the revision column.

These commands describe initial setup. The [phase 1 build](01-first-window.md#observations) verified the five renderer modules together. For an existing checkout, use `GOWORK=off go mod download` and `GOWORK=off go mod verify` with the checked-in versions.

```sh
export GOWORK=off
go version
go mod init github.com/chinmay-sawant/own-browser  # once, if go.mod is absent
go get github.com/chinmay-sawant/ownframe@v0.0.17 \
       github.com/chinmay-sawant/blinkless@v0.2.2 \
       github.com/chinmay-sawant/skialess@v0.2.0 \
       github.com/chinmay-sawant/skialess/ebiten@v0.2.0 \
       github.com/hajimehoshi/ebiten/v2@v2.10.7
go mod tidy
go mod verify
go list -m all
```

At P04.01, after importing the engine, run `GOWORK=off go get github.com/hajimehoshi/ekuma@v0.6.1` and repeat tidy, verification and module listing. Inspect `go.mod` and `go.sum` in the implementation change. Keep any sibling workspace local.

<a id="integration"></a>
## Integration findings

| Source at the selected tag | Consequence for the plan |
|---|---|
| [OwnFrame page ownership](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/api.go) and [load options](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/page_nav.go) | Call page methods from the application loop. Opt into literal HTML on creation and each load. This flag controls Go templates only. |
| [Link dispatch](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/internal/page/nav.go) | Relative targets can be filtered before the app callback. Prove access to raw hrefs and the correct document base. |
| [HTTP helpers](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/documentation/fetch.md) | A flat response header map loses repeated header boundaries. The browser needs the final URL, multiple Set-Cookie values, cache policy and a separate trust decision per request. |
| [Retained edits](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/documentation/features.md#element-patches) | A refused patch can discard the cached tree. Reconstruct the current document after refusal. Never use display operation indexes as lasting DOM identity. |
| [Ekuma host API](https://github.com/hajimehoshi/ekuma/blob/v0.6.1/README.md#host-api) | Verify job ordering at VM boundaries and discard cancelled VMs. Keep Go bindings behind a small adapter while the API is unstable. |
| [Ekuma distribution terms](https://github.com/hajimehoshi/ekuma/blob/v0.6.1/README.md#license) | Check required Unicode and dependency notices before packaging. |
