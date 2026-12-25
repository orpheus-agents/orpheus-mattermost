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
  * Request a review from `@OrpheusReview` on every PR.
  * Merge only after CI passes and all requested reviews are complete.
* PR reviews:
  * Wait for the review to finish before pushing changes. A new push resets the review.
  * Evaluate each comment and address constructive feedback. Reply to every comment and resolve each thread.
  * After addressing feedback, request another review if you have completed fewer than 7 rounds.
  * Aim for a final review with no findings. Allow up to 7 rounds per PR, including the first review.

# Docs
* Write in english
* Follow the principles of Maxim Ilyakhov's "Write, Cut": be concise without losing substance.
* Prefer clear structure, diagrams, and lists over long blocks of text.
