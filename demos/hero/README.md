# The hero film

`index.html` is a HyperFrames composition: one GSAP timeline, 1600x1000.

- `capture.sh` builds this checkout's peer, runs it against `fake-codex` and
  records what it prints in `expected/`. The fake waits 12 seconds, and the
  script waits 40 more, so the times on screen look like a real run. Width 61
  is what the film's window leaves. `--check` compares instead of recording.
  It ignores the "not enforced: secrets" line, which peer prints only on macOS,
  where the film was recorded.
  The run sets `secrets: anything`, because the fake cannot pass the test that
  peer gives a real Codex on macOS before a job. `--check` works only on macOS.
- `build-lines.mjs` turns `expected/` into `lines.js`. It fails when a line the
  film shows, or a fence claim the side text relies on, is gone.
- `render.sh` checks the film and writes `demos/out/hero-{light,dark}.gif` and
  their provenance. It needs Node 22.19+, ffmpeg and the HyperFrames skill
  (`npx skills add heygen-com/hyperframes`); set `HYPERFRAMES_CLI` when the
  skill's `plugin-cli.mjs` lives elsewhere. HyperFrames telemetry is off.

Frames render at 50 fps because a GIF counts time in hundredths of a second: 50
fps is an even 2, while 15 fps alternates 6 and 7 and stutters. Repeated frames
are merged, so the still parts cost nothing. The palette step enlarges the
window's three dots so that their colours survive the 256-colour limit.

The Claude Code and Codex windows are drawn, not captured.
