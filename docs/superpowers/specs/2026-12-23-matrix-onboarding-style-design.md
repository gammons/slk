# Matrix onboarding matches Slack onboarding's look

## Problem

`slk --add-workspace` renders a styled huh onboarding flow: blue title,
muted subtitle, Dracula-themed inputs and confirmations, green progress
and success lines, red error lines. `slk --matrix` first-run login and
device verification still print bare, unstyled terminal prompts.

## Change

Share the Slack onboarding styles (`onboardingStyles`) with the Matrix
prompts. On a terminal, `matrixPrompter` renders huh `Input`, `Confirm`
and password fields with the same `ThemeDracula` theme; `line`, `secret`
and `yes` keep their line-based behavior when stdin is not a terminal
(scripts, tests, piped answers). Login, homeserver discovery, device
approval, recovery-key verification and encryption setup print the same
title/subtitle/progress/success/error patterns as Slack.

No changes to the login protocol, verification flow, stored account, or
Slack onboarding.
