# Test data

The files under `testdata/joomla/` are unmodified copies from the public
Joomla repository at https://github.com/joomla/joomla-cms. They were
downloaded on 2026-12-29 from
`https://raw.githubusercontent.com/joomla/joomla-cms/<tag>/<path>`.

| Tag | Path | SHA-256 |
|---|---|---|
| 3.10.12 | `administrator/manifests/files/joomla.xml` | `a1eabc8b82a92562c23d000d68724dd7235f89ef1659ff1939f157906d961d2f` |
| 3.10.12 | `language/en-GB/en-GB.xml` | `57a75663a973cac5c59aff9e6b9624523d50c7ef4356fd59eb8a27cc26c98b9a` |
| 6.2.2 | `administrator/manifests/files/joomla.xml` | `3102a06e767a9ff9f66e9f9dc00298d6d9eb61158592ea5ca01b910534280e82` |
| 6.2.2 | `language/en-GB/langmetadata.xml` | `b6b91d3e3db8a9572bf339aaba76c014425c5297bac5ea4e0e6ffcae202993cf` |
| 3.4.8 | `administrator/manifests/files/joomla.xml` | `e19fe56e58df19a0e8f704b00642397b9f82b759d2e2d4a15c54a251b3310f4f` |
| 3.4.8 | `language/en-GB/en-GB.xml` | `0ab3f019e60b643eaade9fff50bcaf4271c55f17a6c35d889b9196358c934907` |
| 5.4.12 | `administrator/manifests/files/joomla.xml` | `519fb0d9e4eab4c049e5f05bb52a2ec797797062203d28be742e6c13eda6db98` |
| 5.4.10 | `language/en-GB/langmetadata.xml` | `9a6bcd2aed582a8a90fa7f1a219785d80dc4dd34604241fefa9aa8d58374cf2c` |

The 3.4.8 language file contains version `3.4.3`, and the 5.4.10 language
file contains version `5.4.10`; these are the real values used by the
core version lag and conflict tests.
