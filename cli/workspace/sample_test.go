package workspace

// sample is wsconfig's round-trip fixture, here for the value-grammar tests:
// every value in it must pass Validate.
const sample = `# my harness setup

[workspace default]
server-cid = ws:example.invalid:8539-*
repo       = /abs/path/to/repo
grid       = --under 3f2a9c00000000000000000000000001

[workspace default task 3f2a9c00000000000000000000000001]
resume  = continue
runner  = assigned
forward = -L 3000:127.0.0.1:3000
forward = -R 8080:127.0.0.1:8080

# a second one, for the phone
[workspace phone]
server-cid = ws:example.invalid:8539-*
`
