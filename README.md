# HomeLLM

**Your own AI, on your own computer, usable from anywhere.**

HomeLLM turns a computer at home (Windows, Mac or Linux) into a private AI server. You use it
from your phone or any web browser, at home or away, and everything you send goes **straight
to your computer**, encrypted end to end. There are no ports to open on your router and no VPN.
Your chats, photos and videos never pass through anyone else's server.

What you can do with it:

- **Chat** with a local AI model (through [Ollama](https://ollama.com)), including about photos.
- **Work with files** in one shared folder on your computer (`~/HomeLLM Files`): ask it to
  write a document, make a small website, or read and summarise something you put there.
- **Make pictures** from a description (FLUX), or **restyle a photo** as a cartoon, a painting and so on.
- **Turn a photo into a video**, or make a video from a description (Wan 2.2).
- **HomeLLM Studio**: a playground for learning image-to-video and text-to-video, where every
  setting is explained and you can compare runs side by side.
- **Reach web apps running on your computer** (for example the video-dubbing studio) from
  anywhere.

You reach it from **https://homellm.eiuoo.com** in a browser, or from the Android app
(**+ → Home AI**).

## How it works

```
 Phone or browser ═══════ direct, encrypted connection ═══════ HomeLLM on your computer
         │                                                           │
         └──────── a tiny "introduction" server, used only ──────────┘
                   to find each other (never sees your data)
```

HomeLLM keeps a small outgoing connection to an introduction (signalling) server. When your
phone or browser wants to talk, the two sides meet there once, then connect **directly** to
each other. Every connection is checked against your computer's own key, so even the
introduction server can't listen in.

## What you need

| | Chat | Pictures and video |
|---|---|---|
| **Mac** | Apple silicon, 16 GB or more | 32 GB or more (Wan 5B). 36 GB: about 2.5 min per 2 s clip |
| **Windows** | Any recent PC | NVIDIA GPU, 12 GB or more of VRAM, plus plenty of RAM |
| **Linux** | Any recent PC | NVIDIA GPU, 12 GB or more of VRAM |

Disk space: a chat model is 5–20 GB; the picture and video models are 30–90 GB more.

You also need an account on homellm.eiuoo.com (the same sign-in as the Android app).

## Install

### 1. Install Ollama and a chat model

Download Ollama from [ollama.com](https://ollama.com), then pick a model that fits your
memory, for example:

```bash
ollama pull gemma3:12b
```

### 2. Get HomeLLM

Download the build for your computer from the
[latest successful Deploy run](https://github.com/cisiwen/HomeLLM/actions/workflows/deploy.yml)
(signed in to GitHub, under **Artifacts**: `homellm-darwin-arm64` for an Apple-silicon Mac, `homellm-windows-amd64`
for Windows, `homellm-linux-amd64` for Linux). Unzip it into HomeLLM's folder:

| | HomeLLM's folder |
|---|---|
| Mac | `~/Library/Application Support/HomeLLM` |
| Linux | `~/.config/HomeLLM` |
| Windows | `%AppData%\HomeLLM` |

On a Mac the downloaded programs aren't signed yet, so allow them to run once:

```bash
cd ~/Library/Application\ Support/HomeLLM && chmod +x homellm homellm-studio && xattr -c homellm homellm-studio
```

On Linux, just make them runnable:

```bash
cd ~/.config/HomeLLM && chmod +x homellm homellm-studio
```

(With Go installed you can build it instead: `go build ./cmd/homellm ./cmd/studio`.)

### 3. Set it up and start it

In a terminal, in HomeLLM's folder (on Windows, use PowerShell **as administrator** and write
`.\homellm.exe` instead of `./homellm`):

```bash
./homellm init
```

```bash
./homellm service install
```

`init` writes your settings (`config.json`) using the Ollama model it finds. `service install`
runs HomeLLM in the background: it starts by itself (at login on a Mac, at boot on Windows and
Linux) and restarts if it ever stops. It also starts Ollama if Ollama isn't running.

### 4. Connect your browser

```bash
./homellm code
```

This prints a one-time code such as `7KQM2-XRD4P` (valid for 10 minutes). Open
**https://homellm.eiuoo.com**, sign in, choose **Pair a PC** and type the code. Your computer
now appears in the list; pick it to start chatting.

For the Android app: run `./homellm pair`, scan the QR code with **+ → Home AI**, and answer
`y` in the terminal.

### 5. Optional: pictures, video and Studio

On a Mac (or Linux with NVIDIA), one script installs ComfyUI, the engine behind pictures and
video, and downloads the models. It needs `git` and [uv](https://docs.astral.sh/uv/) (`curl -LsSf
https://astral.sh/uv/install.sh | sh`).

```bash
curl -fsSLO https://raw.githubusercontent.com/cisiwen/HomeLLM/main/deploy/install-comfyui-unix.sh
```

On a Mac (about 35 GB to download):

```bash
sh install-comfyui-unix.sh wan5b flux
```

On a Linux PC with a big NVIDIA GPU (48 GB or more of memory; about 86 GB to download):

```bash
sh install-comfyui-unix.sh wan14b flux
```

To also restyle photos (redraw one as a cartoon, a watercolour, …) add `kontext`, FLUX.1 Kontext
(about 18 GB more; its licence is non-commercial):

```bash
sh install-comfyui-unix.sh kontext
```

Then let HomeLLM pick it up, and restart:

```bash
./homellm init -force && ./homellm service restart
```

HomeLLM now keeps ComfyUI and Studio running too. Studio opens at
**https://homellm.eiuoo.com/studio/** (or http://127.0.0.1:8777 on the computer itself), and
the chat can make pictures and videos.

> **Mac users:** use `wan5b`, not `wan14b`. The larger Wan 14B models need about 34 GB at once,
> and on a Mac, where the GPU shares the computer's memory, that freezes the whole machine.
> Studio and the chat choose the right model for your memory automatically (the chat uses
> Wan 5B on a Mac with less than 48 GB; its clips are 24 fps, so 81 frames is about 3.4 s).
>
> The chat model, the picture/video models and the dubbing studio all share the Mac's memory.
> HomeLLM unloads picture models after 3 minutes unused (`idle-free`) and swaps them with the
> chat model, but a big chat model (e.g. a 31B one, 18 GB) plus Kontext (15 GB) plus a dubbing
> job is more than 36 GB. Run one heavy job at a time, or pick a smaller chat model.

On Windows, install [ComfyUI portable](https://github.com/Comfy-Org/ComfyUI/releases) and the
models by hand, then add `"comfy-dir": "<path to ComfyUI_windows_portable>"` to `config.json`
(see the [developer guide](docs/developer.md)).

## Everyday commands

| Command | What it does |
|---|---|
| `homellm service status` | Is HomeLLM running? |
| `homellm service restart` | Restart it (after changing `config.json`) |
| `homellm service stop` / `start` | Pause it, and start it again |
| `homellm code` | A pairing code for a new browser |
| `homellm pair` | A pairing QR for the Android app |
| `homellm service uninstall` | Stop running in the background |

Run these from HomeLLM's folder. Don't run `homellm` on its own while the service is
running: that starts a second copy, which knocks the first off for a moment.

## Settings

`config.json` in HomeLLM's folder holds your settings; restart after changing it. Useful ones:

| Setting | Meaning |
|---|---|
| `name` | The name shown in your device list |
| `model` | The Ollama chat model, e.g. `gemma3:12b` |
| `images`, `videos` | `comfyui` to make pictures and videos in chat |
| `restyle` | `comfyui` to restyle photos (needs the `kontext` models) |
| `files-dir` | The one folder the chat can read and write (`init` makes `~/HomeLLM Files`); remove it to turn file access off |
| `comfy-dir` | Where ComfyUI is installed |
| `idle-free` | Unload picture/video models after this long unused (Mac default `3m`; `0` keeps them) |
| `studio` | Where `homellm-studio` is, to run Studio |

`homellm -h` lists every setting (the names are the same as the command-line flags).

## The shared folder

The chat can list, read, create and change files in **one folder**, `~/HomeLLM Files`, and
nothing else on your computer: paths that lead outside it (`..`, `/etc/…`, links) are refused,
and it has no way to delete files. Each reply shows what it did (`💾 Created notes/plan.md`).

Anyone you've paired can ask it to change files there, and so can instructions hidden in text it
reads (a pasted web page, say). So keep only things in that folder you're happy for the chat to
change, and copy anything important out. To turn file access off, remove `files-dir` from
`config.json` and restart.

## If something goes wrong

- **Logs** are in HomeLLM's folder: `homellm.log`, `comfyui.log`, `studio.log`.
- **The computer doesn't appear online:** check `homellm service status`, and that the
  computer isn't asleep. On Windows turn off sleep, and allow `homellm.exe` through Windows
  Firewall if the browser can't connect on your home network.
- **The first chat reply is slow:** the model is loading (10 seconds to a minute); later
  replies are quick.
- **Moving to a new computer:** copy the `~/.homellm` folder (your computer's identity) to the
  new one before starting HomeLLM there, and your paired phones and browsers keep working.
  Without it you pair again.

## For developers

How it works inside, building and testing, the protocols, and the AWS deployment are in the
[developer guide](docs/developer.md).
