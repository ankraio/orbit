#!/bin/sh
set -eu
apt-get update && apt-get install -y --no-install-recommends xz-utils && rm -rf /var/lib/apt/lists/*
arch="$(dpkg --print-architecture)"
case "$arch" in
 arm64) node_arch=arm64; node_sha=a44aeb94849a299b22df10b9e622ec2f605c2183501bc40590705131de7c740f ;;
 amd64) node_arch=x64; node_sha=df450af89261115ef9f9e3830c3eeb2cc9213b63c720b1af623cb5dcbe2e02de ;;
 *) exit 1 ;;
esac
curl -fsSL "https://nodejs.org/dist/v22.23.3/node-v22.23.3-linux-${node_arch}.tar.xz" -o /tmp/orbit-node.tar.xz
printf '%s  /tmp/orbit-node.tar.xz\n' "$node_sha" | sha256sum -c -
tar -xJf /tmp/orbit-node.tar.xz -C /usr/local --strip-components=1
rm /tmp/orbit-node.tar.xz
# replace_package NAME VERSION SRI DIRECTORY swaps a vendored package for a fixed release, verified
# against its registry integrity.
replace_package() {
 package_dir="$(mktemp -d)"
 (cd "$package_dir" && npm --cache /tmp/orbit-npm-cache pack --silent "$1@$2" >/dev/null)
 tarball="$package_dir/$1-$2.tgz"
 actual="sha512-$(python3 -c 'import base64,hashlib,sys; print(base64.b64encode(hashlib.sha512(open(sys.argv[1],"rb").read()).digest()).decode())' "$tarball")"
 if [ "$actual" != "$3" ]; then echo "integrity mismatch for $1@$2" >&2; exit 1; fi
 test -d "$4"
 rm -rf "$4" && mkdir "$4" && tar -xzf "$tarball" -C "$4" --strip-components=1
 rm -rf "$package_dir"
}
# code-server 4.146.0, the latest release, vendors undici 7.29.1 (CVE-2026-87018, CVE-2026-109383, CVE-2026-109829,
# CVE-2026-109869); take the fixed patch release of the same major.
replace_package undici 7.30.1 sha512-03KrMbjIFDWQR5RNPrSw3bd1r12JpyFQl9/yxjUbJtqkjmllqC5lFjZh6ujeuJCKr8EOQvRW872Oy/az+nLYxg== /opt/code-server/lib/vscode/node_modules/undici
npm --cache /tmp/orbit-npm-cache install --prefix /opt/orbit-tools --global @openai/codex@0.163.0 @anthropic-ai/claude-code@2.1.302
# The npm bundled with Node 22.23.3 carries vulnerable dependencies (pacote, sigstore, picomatch, ip-address,
# brace-expansion); npm 12.2.0 supports Node ^22.22.2.
# Upgraded after the agent CLIs are installed: npm 12 no longer runs their install scripts by default, and Claude
# Code fetches its native binary in one.
npm --cache /tmp/orbit-npm-cache install --global npm@12.2.0
# npm 12.2.0 still vendors brace-expansion 5.0.9 (CVE-2026-102276, CVE-2026-102278) and undici 6.28.0 (fixed in 6.29.1); take the
# fixed patch releases of the same majors.
replace_package brace-expansion 5.0.11 sha512-awigjhi6cLTh90bdw6+QJ9CtmJmyYhEIi70iCbc8Rozn04Fw9FeQIBjv/E22FFGuCGx1bLJyUfB64x/szUSXUg== /usr/local/lib/node_modules/npm/node_modules/brace-expansion
replace_package undici 6.29.1 sha512-EvRlUt/QqAEvXdQeRMYUfwOQsfzpDztykrG2owGEE/rBOBoYv9uF39ZzsNDh4lTFHhTr2XOZjKkYgueD12ZmGA== /usr/local/lib/node_modules/npm/node_modules/undici
# code-server 4.146.0 vendors tar 7.5.22 (CVE-2026-140229 to CVE-2026-140236, fixed only in tar 8), ws 8.21.0
# (CVE-2026-140009) and cross-spawn 7.0.6 (CVE-2026-137197 to CVE-2026-137199); code-server 4.149.0 fixes only
# cross-spawn. Its one tar call, the agent host's tar.x({file, cwd}), is unchanged in tar 8.
replace_package tar 8.1.3 sha512-fHIMw03Uyq1N9ZKZhNjz3lEgr/vvZ8FtkVMxkXVSNFnNGZiSeEelLsP3RkVEq8kZbyT7u8schJSKAuMZpyOIEg== /opt/code-server/lib/vscode/node_modules/tar
replace_package ws 8.23.0 sha512-wCkmX8QMOrKjgO8HW2WyDbTSGeqkocxgDzS9iR79rEAexty6/2qzilx3Ag8Tqf9ykop3irLKle0MtVn5qjVnoQ== /opt/code-server/lib/vscode/node_modules/ws
replace_package cross-spawn 7.1.2 sha512-8BPK2r+sKWC8sDinRwLwrFMq2lXTBBwzYYEB9LiCznfMurOi4FOvQflq3XOLGG+HPdMSVpe+k/s96+AtDEOgPg== /opt/code-server/node_modules/cross-spawn
npm --version
npm --cache /tmp/orbit-npm-cache cache clean --force
# npm 12.2.3, the latest release, vendors tar 7.5.22 (CVE-2026-140229 to CVE-2026-140236), and tar 8 breaks it.
# The agent CLIs are installed, so the image keeps no package manager, as the Orbit server image does.
rm -rf /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/corepack /usr/local/bin/npm /usr/local/bin/npx /usr/local/bin/corepack
ln -s /opt/orbit-tools/bin/claude /usr/local/bin/claude
# Orbit's OpenRouter credential is for Hermes, never for native Codex login.
printf '#!/bin/sh\nunset OPENAI_API_KEY OPENAI_BASE_URL\nexec /opt/orbit-tools/bin/codex "$@"\n' > /usr/local/bin/codex
chmod +x /usr/local/bin/codex
/opt/venv/bin/pip install --no-cache-dir python-pptx==1.0.2 python-docx==1.2.0
# The CLI works in whichever organisation and cluster the user selects after `ankra login`; Orbit pins neither.
ln -s /usr/local/lib/orbit/ankra /usr/local/bin/ankra
# Smoke-test the tools with a throwaway home: the agent's home must hold nothing root-owned, or the agent cannot
# create ~/.codex or ~/.claude itself.
verify_home="$(mktemp -d)"
HOME="$verify_home" node --version
HOME="$verify_home" codex --version
HOME="$verify_home" claude --version
HOME="$verify_home" ankra --version
rm -rf "$verify_home" /tmp/orbit-npm-cache
if find /home/agent -mindepth 1 ! -user agent | grep -q .; then
  echo 'install-tools.sh left root-owned files in /home/agent' >&2
  exit 1
fi
