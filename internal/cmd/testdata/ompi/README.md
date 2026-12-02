These files are examples from the Open Memory Protocol Initiative (OMPI)
exchange-and-runtime working spec v0.6, the editors' draft of 2026-11-09 (spec
text is CC BY 4.0): https://the-ai-disclosures-project.github.io/Open-Memory-Protocol/

- `appendix-a-memory.json` is the example memory at the top of the spec.
- `appendix-a-manifest.json` is the manifest example in Notes D.1 (the working
  text, which still reads `protocol_version` 0.5).
- `appendix-b-memory.json` is the smallest conforming memory (Appendix B).

The compliance tests in `memory_compliance_test.go` are pinned to this spec version.
When the spec moves, update these files and the pin together.
