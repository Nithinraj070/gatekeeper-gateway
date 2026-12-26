# Contributing

1. Discuss intended behavior or security boundaries before changing route policy.
2. Use small, meaningful commits. Do not commit credentials, generated binaries,
   client data, or unrelated changes.
3. Run gofmt, go vet, go test, race tests where supported, and the binary smoke test.
4. Add regression coverage for bugs. Include both success and refusal paths
   for authentication, routing, limits and configuration changes.
5. Document limitations, especially changes affecting retries, identity or access.

Submitting a contribution indicates agreement that it is provided under the MIT license.
