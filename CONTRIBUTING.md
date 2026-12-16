# Contributing

Thanks for your interest! tarxiv is in early development, so please open an issue to discuss larger changes before sending a pull request.

- `make test lint` must pass. Tests must run offline: use the Atom fixtures in `testdata/arxiv/` and the fake Ollama server instead of live services.
- Keep packages within their responsibilities as described in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
- Be polite to arXiv: never add code paths that bypass the client's rate limiter.
- Prompt or Modelfile changes should come with before/after examples on a few real papers (see [docs/PROMPTS.md](docs/PROMPTS.md)).
