# Contributing

When contributing to this repository, please first discuss the change you wish to make via issue,
email, or any other method with the owners of this repository before making a change.

Please note we have a code of conduct, please follow it in all your interactions with the project.

## Contributor License Agreement (CLA)

Before we can accept your contributions, you must sign our [Contributor License Agreement (CLA)](CLA.md). This is a one-time requirement for all contributors that ensures:

- You have the right to contribute your work
- AxonOps can use your contributions in the project
- Your contributions are properly licensed

When you open your first pull request, our CLA Assistant bot will automatically check if you've signed the CLA. If you haven't, it will provide instructions on how to sign it. The process is quick and only needs to be done once.

## Branching

Developers must use a branch that it is linked to an opened issue. This is easily achieved by creating
the branch from the GitHub UI.

1. Browse to the issue your changes relate to
2. On the right hand side, ensure the issue is assigned to the developer and it has been labelled
3. Use the `Create a branch` and follow the on-screen instructions

![Create a branch](./docs/create-branch.png)

4. Our primary branch is `main` and all branches should be created from `main`.

## Code Signing

All commits must be signed. Please refer to the GitHub documention on how to set up your account.

https://docs.github.com/en/authentication/managing-commit-signature-verification/about-commit-signature-verification

## Pull Request Process

1. Ensure any install or build dependencies are removed before the end of the layer when doing a
   build.
2. Ensure all files contain the copyright notice
3. It's strongly advised you use `linting` for your code. This will be enforced in the near future.
   https://pre-commit.com/
4. **Run the test suite** before submitting your PR:
   ```sh
   # Go unit tests and the Gherkin scenarios
   make -C go test
   make -C go bdd

   # Formatting and vet (also for Windows and macOS)
   make -C go fmt-check
   make -C go vet

   # jest tests of the renderer helpers
   npm test
   ```
   See the [Testing Guide](TESTING.md) for more details on writing and running tests.
5. When creating a PR, the target branch should always be `main`
6. All tests must pass in CI before the PR can be merged

## Tagging and releasing

This project will be using [semantic versioning](https://github.com/semver/semver/blob/master/semver.md):

Given a version number MAJOR.MINOR.PATCH, increment the:

- MAJOR version when you make major changes that include incompatibilities witht the previous release
- MINOR version when you add functionality in a backward compatible manner
- PATCH version when you make backward compatible bug fixes

## Code of Conduct

### Our Pledge

In the interest of fostering an open and welcoming environment, we as
contributors and maintainers pledge to making participation in our project and
our community a harassment-free experience for everyone, regardless of age, body
size, disability, ethnicity, gender identity and expression, level of experience,
nationality, personal appearance, race, religion, or sexual identity and
orientation.

### Our Standards

Examples of behavior that contributes to creating a positive environment
include:

* Using welcoming and inclusive language
* Being respectful of differing viewpoints and experiences
* Gracefully accepting constructive criticism
* Focusing on what is best for the community
* Showing empathy towards other community members

Examples of unacceptable behavior by participants include:

* The use of sexualized language or imagery and unwelcome sexual attention or
advances
* Trolling, insulting/derogatory comments, and personal or political attacks
* Public or private harassment
* Publishing others' private information, such as a physical or electronic
  address, without explicit permission
* Other conduct which could reasonably be considered inappropriate in a
  professional setting

### Our Responsibilities

Project maintainers are responsible for clarifying the standards of acceptable
behavior and are expected to take appropriate and fair corrective action in
response to any instances of unacceptable behavior.

Project maintainers have the right and responsibility to remove, edit, or
reject comments, commits, code, wiki edits, issues, and other contributions
that are not aligned to this Code of Conduct, or to ban temporarily or
permanently any contributor for other behaviors that they deem inappropriate,
threatening, offensive, or harmful.

### Scope

This Code of Conduct applies both within project spaces and in public spaces
when an individual is representing the project or its community. Examples of
representing a project or community include using an official project e-mail
address, posting via an official social media account, or acting as an appointed
representative at an online or offline event. Representation of a project may be
further defined and clarified by project maintainers.

### Enforcement

Instances of abusive, harassing, or otherwise unacceptable behavior may be
reported by contacting the project team at [INSERT EMAIL ADDRESS]. All
complaints will be reviewed and investigated and will result in a response that
is deemed necessary and appropriate to the circumstances. The project team is
obligated to maintain confidentiality with regard to the reporter of an incident.
Further details of specific enforcement policies may be posted separately.

Project maintainers who do not follow or enforce the Code of Conduct in good
faith may face temporary or permanent repercussions as determined by other
members of the project's leadership.

### Attribution

This Code of Conduct is adapted from the [Contributor Covenant][homepage], version 1.4,
available at [http://contributor-covenant.org/version/1/4][version]

[homepage]: http://contributor-covenant.org
[version]: http://contributor-covenant.org/version/1/4/
