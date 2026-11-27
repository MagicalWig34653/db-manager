#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Check the Swift driver spike lockfile and its bundled third-party notices.

Static checks only (no network, no Swift toolchain, no third-party modules):
- swift-nio-ssl is pinned to a release that vendors the Apache-2.0 BoringSSL revision.
- The verbatim upstream notice texts exist and match their recorded SHA-256 values.
- The German notice page names the pinned revisions and explains the outdated OpenSSL reference.
- The container image does not ship the spike, so it must not claim BoringSSL content.
"""
from pathlib import Path
import hashlib
import json
import re
import sys

root = Path(__file__).resolve().parent.parent
spike = root / 'spikes' / 'drivers' / 'swift'
notices = spike / 'licenses'
MIN_NIO_SSL = (2, 37, 6)  # first release with BoringSSL 8eb25be6 (Apache-2.0 relicensed tree)
NIO_SSL_BORINGSSL = '8eb25be6fa18d475291122887a7bccd3762ff236'
CRYPTO_BORINGSSL = '0226f30467f540a3f62ef48d453f93927da199b6'

# File name -> SHA-256 of the unchanged upstream text.
VERBATIM = {
    'boringssl-LICENSE.txt': '827c8d8fc207c2392794eef9e00fe246f9f61fdcc132556c275be3dd8c3cd97f',
    'boringssl-fiat-LICENSE.txt': '9eacbcb81be660840c714a560a9d65ba07913db98dd4baf969f78dd499fdd60f',
    'swift-nio-ssl-LICENSE.txt': 'cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30',
    'swift-nio-ssl-NOTICE.txt': '03e8ca5c65a3df21fe1ab48eef91bca7d370db56c290d8ef16eaaa09ba322abe',
    'swift-crypto-LICENSE.txt': 'cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30',
    'swift-crypto-NOTICE.txt': 'b3ddc2ae068e76b3beb71be03c0400f90090f9469aa491bf7b1ac42320af37b8',
}
errors = []


def pinned(identity):
    data = json.loads((spike / 'Package.resolved').read_text())
    for pin in data['pins']:
        if pin['identity'] == identity:
            return pin['state']
    return {}


state = pinned('swift-nio-ssl')
version = state.get('version', '0')
parsed = tuple(int(part) for part in re.findall(r'\d+', version)[:3])
if parsed < MIN_NIO_SSL:
    errors.append(f'Package.resolved: swift-nio-ssl {version} is older than {".".join(map(str, MIN_NIO_SSL))}')
if not re.fullmatch(r'[0-9a-f]{40}', state.get('revision', '')):
    errors.append('Package.resolved: swift-nio-ssl has no full commit revision')

for name, digest in VERBATIM.items():
    path = notices / name
    if not path.is_file():
        errors.append(f'{path.relative_to(root)}: missing')
    elif hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        errors.append(f'{path.relative_to(root)}: differs from the recorded upstream text (must stay unchanged)')

page = notices / 'THIRD-PARTY-NOTICES.md'
if not page.is_file():
    errors.append(f'{page.relative_to(root)}: missing')
else:
    text = page.read_text()
    for needed in (version, state.get('revision', '?'), NIO_SSL_BORINGSSL, CRYPTO_BORINGSSL, 'Apache-2.0',
                   'ISC', 'veraltet', 'unverändert'):
        if needed not in text:
            errors.append(f'{page.relative_to(root)}: does not mention {needed!r}')
    for name in VERBATIM:
        if name not in text:
            errors.append(f'{page.relative_to(root)}: does not list {name}')

inventory = (spike.parent / 'LIZENZEN.md').read_text()
if not re.search(rf'swift-nio-ssl\]\([^)]*\) \| `{re.escape(version)}`', inventory):
    errors.append(f'spikes/drivers/LIZENZEN.md: swift-nio-ssl row does not match Package.resolved {version}')

# The Go image never contains the Swift spike; BoringSSL notices there would be a false claim.
dockerfile = (root / 'Dockerfile').read_text()
dockerignore = (root / '.dockerignore').read_text().split()
if 'spikes' not in dockerignore:
    errors.append('.dockerignore: spikes must stay excluded from the build context')
if re.search(r'^COPY\s+.*spikes', dockerfile, re.M):
    errors.append('Dockerfile: copies from spikes/; then the BoringSSL notices must ship in the image')

if errors:
    print('\n'.join(errors), file=sys.stderr)
    sys.exit(1)
print(f'Swift spike notices OK (swift-nio-ssl {version}, BoringSSL {NIO_SSL_BORINGSSL[:8]}, swift-crypto BoringSSL {CRYPTO_BORINGSSL[:8]})')
