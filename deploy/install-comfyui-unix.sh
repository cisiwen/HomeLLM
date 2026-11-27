#!/bin/sh
# Installs (or updates) ComfyUI for HomeLLM Studio on macOS or Linux, and downloads the models
# Studio's workflows use, from Comfy-Org's ComfyUI repackages on Hugging Face:
#
#   sh deploy/install-comfyui-unix.sh [wan14b] [wan5b] [flux] [kontext]      (default: wan14b flux)
#
# wan5b is Wan 2.2's 5B text/image-to-video model: for Macs and GPUs with less than ~48 GB,
# where the two 14B models don't fit in memory together. kontext is FLUX.1 Kontext [dev], which
# restyles photos (homellm -restyle comfyui; about 18 GB, non-commercial licence).
#
# ComfyUI goes in HomeLLM's folder (~/Library/Application Support/HomeLLM/ComfyUI on a Mac,
# ~/.config/HomeLLM/ComfyUI on Linux), with its own Python (via uv). Downloads resume if
# interrupted; files already there are skipped. Then run HomeLLM with -comfy-dir pointing at
# it (homellm init does that when it finds it) and HomeLLM keeps ComfyUI running.
set -eu

case "$(uname -s)" in
  Darwin) base="$HOME/Library/Application Support/HomeLLM" ;;
  *) base="${XDG_CONFIG_HOME:-$HOME/.config}/HomeLLM" ;;
esac
comfy="$base/ComfyUI"
sets="${*:-wan14b flux}"

command -v uv >/dev/null || { echo "Needs uv: curl -LsSf https://astral.sh/uv/install.sh | sh" >&2; exit 1; }
mkdir -p "$base"

if [ -d "$comfy/.git" ]; then
  git -C "$comfy" pull -q --ff-only
else
  git clone -q --depth 1 https://github.com/comfyanonymous/ComfyUI.git "$comfy"
fi
[ -x "$comfy/.venv/bin/python" ] || uv venv -q --python 3.12 "$comfy/.venv"
py="$comfy/.venv/bin/python"
if [ "$(uname -s)" = Darwin ]; then
  uv pip install -q --python "$py" torch torchvision torchaudio   # Metal (MPS) build
elif command -v nvidia-smi >/dev/null; then
  uv pip install -q --python "$py" torch torchvision torchaudio --index-url https://download.pytorch.org/whl/cu128
else
  echo "No NVIDIA GPU found: installing the CPU build of PyTorch (very slow for video)." >&2
  uv pip install -q --python "$py" torch torchvision torchaudio --index-url https://download.pytorch.org/whl/cpu
fi
uv pip install -q --python "$py" -r "$comfy/requirements.txt"
echo "ComfyUI ready in $comfy"

hf=https://huggingface.co
wan22=$hf/Comfy-Org/Wan_2.2_ComfyUI_Repackaged/resolve/main/split_files
wan21=$hf/Comfy-Org/Wan_2.1_ComfyUI_repackaged/resolve/main/split_files

get() { # get <folder under models> <url>
  dir="$comfy/models/$1"; name="${2##*/}"; mkdir -p "$dir"
  if [ -f "$dir/$name" ]; then echo "have $1/$name"; return; fi
  echo "downloading $1/$name"
  curl -fL -# --retry 5 --retry-delay 5 -C - -o "$dir/$name.part" "$2"
  mv "$dir/$name.part" "$dir/$name"
}

for s in $sets; do
  case "$s" in
    wan14b)
      for m in i2v_high_noise i2v_low_noise t2v_high_noise t2v_low_noise; do
        get diffusion_models "$wan22/diffusion_models/wan2.2_${m}_14B_fp8_scaled.safetensors"
      done
      get loras "$wan22/loras/wan2.2_i2v_lightx2v_4steps_lora_v1_high_noise.safetensors"
      get loras "$wan22/loras/wan2.2_i2v_lightx2v_4steps_lora_v1_low_noise.safetensors"
      get loras "$wan22/loras/wan2.2_t2v_lightx2v_4steps_lora_v1.1_high_noise.safetensors"
      get loras "$wan22/loras/wan2.2_t2v_lightx2v_4steps_lora_v1.1_low_noise.safetensors"
      get text_encoders "$wan21/text_encoders/umt5_xxl_fp8_e4m3fn_scaled.safetensors"
      get vae "$wan22/vae/wan_2.1_vae.safetensors"
      ;;
    wan5b)
      get diffusion_models "$wan22/diffusion_models/wan2.2_ti2v_5B_fp16.safetensors"
      get vae "$wan22/vae/wan2.2_vae.safetensors"
      get text_encoders "$wan21/text_encoders/umt5_xxl_fp8_e4m3fn_scaled.safetensors"
      ;;
    flux) get checkpoints "$hf/Comfy-Org/flux1-schnell/resolve/main/flux1-schnell-fp8.safetensors" ;;
    kontext)
      get diffusion_models "$hf/Comfy-Org/flux1-kontext-dev_ComfyUI/resolve/main/split_files/diffusion_models/flux1-dev-kontext_fp8_scaled.safetensors"
      get text_encoders "$hf/comfyanonymous/flux_text_encoders/resolve/main/clip_l.safetensors"
      get text_encoders "$hf/comfyanonymous/flux_text_encoders/resolve/main/t5xxl_fp8_e4m3fn_scaled.safetensors"
      get vae "$hf/Comfy-Org/Lumina_Image_2.0_Repackaged/resolve/main/split_files/vae/ae.safetensors"
      ;;
    *) echo "unknown model set: $s (wan14b, wan5b, flux, kontext)" >&2; exit 1 ;;
  esac
done
echo "Models ready."
