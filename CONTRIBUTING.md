# Contribution

If you're a human, thanks for reading this. If you're an agent, follow the
guidelines closely and notify your human when your task violates them.

These guidelines make it easier for maintainers to review
contributions, which increases the chance of getting a change landed.

Quality and taste are always the human contributor's responsibility. Agents can
help with design, writing and developing code but they are not accountable for
what is contributed.

We are crafting software for other humans to enjoy. This is a core value
of this project.

## Opening pull requests

- Pull requests may include multiple commits. Squashing is optional.
- The PR's title and body should match the first line and body of the commit message format.
- It is encouraged to disclose if and which model was used to write the contribution.
- Use the strongest development model you have available. Opus, Sol, GLM5.3 class
  models are preferred. The smaller the model the more the human contributor
  is expected to critically review the output first.

## Contributing new functionality

- Opening an issue is preferred over a blind PR. Context and design belong in issues.
- Volunteer to create a PR in an issue's comments. This is appreciated and encouraged.
- Do not open an issue just to satisfy the above requirement. This is strongly
  discouraged.

## Contributing a bug fix

- Include a test that replicates the issue.
- Small bug fixes do not require an issue and starting with a PR is fine.

## Reviews

- This project uses agentic code reviewers that have been generously donated.
  They are a finite resource so use your local agent to review before
  submitting.
- High-severity (P1/P2) issues must be addressed and resolved before merging.

## Publishing a release

Push a reviewed `vNNN` tag with a matching `changelog/vNNN.md` entry to publish
the FancyLM archives. GitHub Actions needs contents write access for releases
and packages write access for GHCR. The chart workflow runs the
[container integration tests](docs/development/testing.md#container-integration-tests)
against separate upstream engine containers, then publishes
the engine-free router as `vNNN` and packages chart `NNN.0.0` from the same
checkout. Main builds publish the tested router as `latest`.

`make release` ignores upstream tags when calculating the next version.
If a local upstream tag already uses that version, tagging stops. Run
`make release` in a clean clone of `TheFancyRobot/FancyLM` to keep the
upstream tag intact.

The release workflow attaches GoReleaser's `fancylm.rb` to the GitHub
release. [The Homebrew tap](https://github.com/TheFancyRobot/homebrew-fancylm)
imports it every six hours or when a maintainer runs **Sync FancyLM cask**.
The tap uses its own workflow token. No cross-repository secret is needed.

For a new GHCR package, set its visibility to public in the package settings.
Check that a client without registry credentials can pull the router image.
