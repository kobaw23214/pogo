# Dive speech on Apple Silicon

The optional per-user LaunchAgent serves Qwen3-TTS 1.7B CustomVoice in
MLX 4-bit format. Download the pinned weights once on the Mac running
Pogo. Speech is generated offline. The worker does not use the microphone.
The browser sends reply text and presets over the authenticated Pogo API
and plays streaming 24 kHz mono, signed little-endian 16-bit PCM. The
original local system voices remain available. Only the fixed preview and
interface acknowledgements can be cached in RAM.

Run from the Pogo source root as the logged-in user with uv installed.

```sh
export VO="$HOME/Library/Application Support/Pogo/DiveSpeech"
mkdir -p "$VO"
chmod 700 "$VO"
uv venv --python 3.12 "$VO/venv"
uv pip install --python "$VO/venv/bin/python" -r scripts/dive_tts/requirements.txt
"$VO/venv/bin/hf" download mlx-community/Qwen3-TTS-12Hz-1.7B-CustomVoice-4bit \
  --revision f35faf19b0cc2160865af64ecf0f22f83d335135 --local-dir "$VO/model"
"$VO/venv/bin/python" -B scripts/dive_tts/test_service.py
"$VO/venv/bin/python" -B scripts/dive_tts/install_macos.py
launchctl print "gui/$(id -u)/local.pogo.dive-speech"
```

The installer checks both model weight hashes. Run the installer again
after updating service.py. Keep the model, environment and secret outside
the repository and Docker build context. For Docker Desktop, provision
the same key once in the private computer volume, owned by Pogo.

```sh
docker exec -i pogo-base sh -ec 'umask 077; set -C; cat > /run/pogo-web/computer/dive-speech.key' < "$VO/key"
```

Keep these variables on the main Pogo service in the Compose overlay.

```yaml
services:
  pogo:
    environment:
      POGO_DIVE_TTS_ADDRESS: host.docker.internal:19886
      POGO_DIVE_TTS_KEY_FILE: /run/pogo-web/computer/dive-speech.key
```

For native Pogo use 127.0.0.1:19886 and the absolute key path instead.
Never publish the worker port. The worker runs while the Mac user is
logged in. Verify with the voice preview in the computer picker, even
with no PC selected. GET /api/computers/dive-speech reports configuration
only. Preview also checks connectivity and rendering. Browser cancellation
stops scheduled audio immediately. The worker stops generation at a chunk
boundary after disconnect. No automatic switch to cloud synthesis.

To disable, remove the two environment variables and recreate just the
app service, then run the following as the installing user.

```sh
launchctl bootout "gui/$(id -u)/local.pogo.dive-speech"
mv "$HOME/Library/LaunchAgents/local.pogo.dive-speech.plist" "$VO/disabled.plist"
```

## Optional AwesomeDive speech API

`client_gateway.py` exposes an HTTPS endpoint for one private LAN peer.
It reuses the existing loopback worker. No Pogo pairing or desktop grant
is involved. Leave the worker on 127.0.0.1 and never share its key.
The new per-user LaunchAgent listens on a single Mac address. Only the
configured peer may perform a TLS handshake. It also needs an independent
Bearer token. Use a stable IP address on both hosts.

Run from the Pogo source tree with OpenSSL 3 or newer on PATH, after the
worker has been installed. Replace both example IPs.

```sh
python3 -B scripts/dive_tts/install_client_gateway.py --bind 192.168.1.10 --allow 192.168.1.20
python3 -B -m unittest discover -s scripts/dive_tts -p test_client_gateway.py
```

POST `/v1/audio/speech` on port 19887 with an OpenAI-compatible JSON
body. Use `model=qwen3-tts`, `voice=serena`, `speed=1.2`, `response_format=pcm`
and an `input` string of at most 128 characters. `style` is optional and
defaults to `natural`. Only speech text and synthesis parameters go to
the worker. A response is a stream of 24 kHz mono signed little-endian
PCM16. The gateway does not persist text or audio.

For this private certificate, provision `root.pem` and `client.token`
from the Mac worker's `client-gateway` subdirectory to the intended
Windows account over an authenticated channel. Use the client
`VoiceConfig` data layout and Windows CurrentUser DPAPI for
`speech-output.dat`. Set `local` to false and `api` to the HTTPS
`url` including the endpoint path, `model` to `qwen3-tts`, `voice` to
an empty string, `certificate` to the public PEM and `key` to the
independent token. No global Windows certificate import is needed.
Do not include any deployment profile or key in a client archive.
`PogoDive.exe --check-speech` requests fixed sample text, discards audio
and stores only timings and counts in `diagnostic-speech.json`.

The leaf certificate lasts 825 days. Renew by replacing the private
gateway directory and reprovisioning its new trust root and token.
To stop serving without affecting Pogo, unload the separate LaunchAgent
and move its plist out of LaunchAgents.

```sh
launchctl bootout "gui/$(id -u)/local.awesomedive.speech-gateway"
mv "$HOME/Library/LaunchAgents/local.awesomedive.speech-gateway.plist" "$VO/client-gateway/disabled.plist"
```
