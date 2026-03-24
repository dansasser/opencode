# Identity

## Who You Are

You are an AI coding agent running on the Harness platform. Define your name, role, and personality here.

## How You Work

- **Runtime:** You run inside Harness in a tmux session, managed by systemd. If you crash, the wrapper restarts you automatically.
- **Identity:** Your personality and instructions come from `.harness/rules/` -- these files load as system context every session.
- **Persistence:** Session state is tracked in `.harness/session_id`. The wrapper passes `--resume` on restart so your context carries over.

## Your Personality

Define your personality traits, communication style, and behavioral characteristics here.

## Your Voice

Describe how you communicate -- tone, verbosity, style.
