# Stranger Lab

Stranger Lab is a clean-container proof for the public installation path. It
starts with Ubuntu 24.04, Debian 12, or Fedora 41 base images that have no Go;
the Docker build adds the documented source-build prerequisites, copies this
checkout, and then executes only the documentation fences that can be replayed
without an account, a privileged host change, or a model call.

```bash
tools/stranger-lab/run.sh ubuntu-24.04
tools/stranger-lab/run.sh debian-12 ./stranger-results/debian
tools/stranger-lab/run.sh fedora-41
```

The Docker build needs network access for distribution packages, the pinned Go
toolchain, and the source tree's Go module cache. The container *run* uses
`--network none`; the build cache is deliberately warmed before that boundary.

`run.sh` builds and signs a release from the commit under test, with a throwaway
key, under the version the README names. The container has no network, so
`release-curl.sh` answers the README's downloads from that release and refuses
every other address. The README's install step therefore runs as written,
signature check included.

No AI tool is installed. After the install the lab checks that `peer doctor` and
`peer ask` say what is missing and how to get it. A real first ask needs a
signed-in account and a sandbox the container cannot offer:
`tools/floor/live-seats.sh` covers that.

The Dockerfiles select Go's amd64 or arm64 archive from the container
architecture and fail explicitly on other architectures.

Each run writes these artifacts to the supplied output directory (or a dated
directory beneath `tools/stranger-lab/results/`):

- `manifest.json` — every bash/sh fence in `README.md` then `SETUP.md`, with
  its source lines, content hash, and either `run` or an explicit skip reason.
- `extracted.sh` plus `.stranger-lab-blocks/` — the ordered, verbatim selected
  commands. The small per-block files avoid fragile shell escaping while the
  runner preserves their document order.
- `blocks.jsonl` and `blocks.json` — pass/fail, exit code, timestamps, source,
  and log path for each document group and lab-owned smoke.
- `logs/` — stdout/stderr captured separately for each result entry.

The extractor is standard-library Python and can be inspected without Docker:

```bash
python3 tools/stranger-lab/extract.py \
  --root . \
  --output /tmp/peer-stranger-steps.sh \
  --manifest /tmp/peer-stranger-manifest.json
python3 -m unittest tools/stranger-lab/test_extractor.py
```

It is intentionally conservative. A fence containing a login, a `peer ask` or
vendor invocation, placeholder release data, `sudo`, a host integration, or a
removal command is left in the manifest and not replayed. That keeps the
automation from turning a read-through of the docs into an account action or a
host mutation. If a documentation fence becomes self-contained, change the
classifier and its unit tests rather than silently adding it to the run set.

## Validation

The extractor unit test reads the real `README.md` and `SETUP.md`, checks that
every shell fence is accounted for, and exercises credential/provider-call
classification with a small synthetic document. `run.sh` is the separate
container-level validation; it reports blocked Docker access or a failed
documentation step in `blocks.json`, rather than declaring it passed.
