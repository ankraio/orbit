# Security policy

Please report vulnerabilities privately to **security@ankra.ai**, or through GitHub's
[private vulnerability reporting](https://github.com/ankraio/orbit/security/advisories/new). Do not open a public issue.

Include what you found, how to reproduce it, and the commit or image you tested. We acknowledge reports within three
working days and tell you when a fix ships.

Orbit runs agents with a real computer and a shell. Treat every agent computer as untrusted: run Orbit behind TLS,
keep `ORBIT_SIGNUP` off unless you mean to offer accounts to anyone, and never expose the desktop worker directly.
