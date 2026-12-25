# AGENTS.md

Read [README.md](README.md).

# Environment
* Go 1.27

# General rules
* Do not preserve backward compatibility.
* Choose the simplest implementation that fully meets the current requirements.
* Prefer established, well-maintained libraries over custom implementations.
* Fix the cause, not the symptom.
* Suggest best practices, even if they may require refactoring.

# Development workflow
* Always write a comprehensive test suite covering the implementation alongside the implementation itself.
* Run `make fix gofix check` after completing the implementation.
* Pull requests:
  * Make sure CI passes before merging.
  * Request a review from `@OrpheusReview` on every PR.
* PR reviews:
  * Evaluate each comment and address constructive feedback.
  * Wait for the review to finish before pushing changes. A new push resets the review.
  * Reply to every comment, resolve each thread, then request another review.
  * Aim for a review with no new comments. Limit each PR to 7 review rounds.

# Docs
* Write in english
* Follow the principles of Maxim Ilyakhov's "Write, Cut": be concise without losing substance.
* Prefer clear structure, diagrams, and lists over long blocks of text.
