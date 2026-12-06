#!/usr/bin/env python3
"""Start the Go API and the built Next.js UI. .env is parsed as data, never executed."""
import os, pathlib, signal, subprocess, sys, shutil, time, json, urllib.request
root = pathlib.Path(__file__).resolve().parents[1]
env = os.environ.copy()
config = root / '.env'
if not config.exists():
    sys.exit('Create .env from .env.example and set a workspace password first.')
for line in config.read_text().splitlines():
    if not line.strip() or line.lstrip().startswith('#'): continue
    key, sep, value = line.partition('=')
    if sep: env[key.strip()] = value.strip().strip('"').strip("'")
env.setdefault('NEXT_TELEMETRY_DISABLED', '1')
env.setdefault('GOPATH', '/private/tmp/orbit-go')
env.setdefault('GOCACHE', '/private/tmp/orbit-go-build')
env.setdefault('GOMODCACHE', '/private/tmp/orbit-go-mod')
(root / '.data').mkdir(exist_ok=True, mode=0o700)
subprocess.run(['go','build','-o',str(root/'.data/orbit'),'./cmd/orbit'],cwd=root/'backend',env=env,check=True)
env['ORBIT_DB'] = str(root / '.data/orbit.db')
(root/'.data/server.pid').write_text(str(os.getpid()))
processes = []
def shutdown():
    for p in processes:
        if p.poll() is None: p.terminate()
    for p in processes:
        try: p.wait(timeout=8)
        except subprocess.TimeoutExpired: p.kill()
    (root/'.data/server.pid').unlink(missing_ok=True)
def stop(*_):
    shutdown()
    sys.exit(0)
signal.signal(signal.SIGTERM,stop)
signal.signal(signal.SIGINT,stop)
try:
    if env.get('ORBIT_LOCAL_MODEL') == 'true':
        model_file = pathlib.Path(env.get('ORBIT_LOCAL_MODEL_FILE', str(root/'.data/models/qwen3-8b.gguf'))).expanduser()
        if not model_file.is_absolute():
            model_file = root / model_file
        if not model_file.is_file():
            raise RuntimeError('Local GGUF model missing: '+str(model_file))
        executable = shutil.which('llama-server')
        if not executable:
            raise RuntimeError('Install llama.cpp (llama-server) before enabling ORBIT_LOCAL_MODEL.')
        if not env.get('OPENAI_API_KEY'):
            raise RuntimeError('Set a private OPENAI_API_KEY for the local model server.')
        local_url = 'http://127.0.0.1:11434/v1/models'
        def model_ready():
            try:
                request = urllib.request.Request(local_url, headers={'Authorization':'Bearer '+env['OPENAI_API_KEY']})
                with urllib.request.urlopen(request, timeout=2) as response:
                    models = json.load(response)
                    return any(m['id'] == env['LLM_MODEL'] for m in models.get('data', []))
            except (OSError, ValueError):
                return False
        if not model_ready():
            model_log = open(root/'.data/local-model.log', 'a')
            model_env = {**env, 'LLAMA_API_KEY': env['OPENAI_API_KEY']}
            model = subprocess.Popen([
                executable, '--model', str(model_file), '--alias', env['LLM_MODEL'],
                '--host', '127.0.0.1', '--port', '11434', '--device', 'none',
                '--no-op-offload', '--no-kv-offload', '--n-gpu-layers', '0',
                '--ctx-size', '65536', '--batch-size', '512', '--ubatch-size', '128', '--rope-scaling', 'yarn', '--rope-scale', '2',
                '--yarn-orig-ctx', '32768', '--cache-type-k', 'q8_0', '--cache-type-v', 'q4_0',
                '--flash-attn', 'on', '--no-warmup', '--parallel', '1', '--threads', '6', '--jinja', '--reasoning', 'off'
            ], cwd=root, env=model_env, stdout=model_log, stderr=subprocess.STDOUT)
            processes.append(model)
            print('Loading local Qwen3 8B model…', flush=True)
            deadline = time.monotonic() + 180
            while not model_ready():
                if model.poll() is not None or time.monotonic() > deadline:
                    raise RuntimeError('Local model did not start; see .data/local-model.log')
                time.sleep(1)
            print('Local model ready: '+env['LLM_MODEL'], flush=True)
    standalone = root/'frontend/.next/standalone'
    shutil.copytree(root/'frontend/public', standalone/'public', dirs_exist_ok=True)
    shutil.copytree(root/'frontend/.next/static', standalone/'.next/static', dirs_exist_ok=True)
    web_env = {**env, 'PORT': '3000', 'HOSTNAME': '127.0.0.1'}
    processes.append(subprocess.Popen(['node','server.js'],cwd=standalone,env=web_env))
    processes.append(subprocess.Popen([str(root/'.data/orbit')],cwd=root,env=env))
    print('Orbit: '+env.get('ORBIT_ORIGIN','http://localhost:8080'),flush=True)
    while True:
        for p in processes:
            if p.poll() is not None:
                raise RuntimeError("An Orbit service stopped; check the process output and .data/local-model.log")
        time.sleep(1)
except Exception as error:
    print("Orbit startup failed: "+str(error), file=sys.stderr, flush=True)
    sys.exit(1)
finally:
    shutdown()
