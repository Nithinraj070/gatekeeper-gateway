# Third-party notices

The Gatekeeper source is offered under the MIT license. It uses the Go standard
library and one external module, [golang-jwt/jwt v5.4.0](https://github.com/golang-jwt/jwt/releases/tag/v5.4.0), under the MIT license. The exact upstream license is included in [third-party/golang-jwt-LICENSE.txt](third-party/golang-jwt-LICENSE.txt) and in prebuilt archives and container images. The module checksums are pinned in go.sum.

Binary redistribution includes the Go runtime and may include packages vendored
by the Go standard library (golang.org/x/crypto, x/net, x/sys, and x/text).
These retain their own licenses and notices. Official Go distribution license:
https://go.dev/LICENSE. Prebuilt archives include the relevant license files
from the toolchain used for the build.
