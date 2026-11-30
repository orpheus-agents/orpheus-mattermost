# Continuing after sandbox deletion

Orpheus expires paused reusable sandboxes after a configured retention period
(default 14 days). When the previous sandbox is deleting, deleted, or unavailable,
the next new request starts a new session in the same Mattermost thread. The
connector rebuilds context and attachments from the available thread history.
Files and processes created only inside the old sandbox cannot be restored.

If deletion races with submission, the connector rereads acceptance history
before rebuilding unaccepted input. A run that was accepted and then failed with
`sandbox_lost` is reported as failed and is not automatically rerun. Send a new
request to continue.

An undelivered clarification from a successfully completed run takes precedence
over new requests in the thread. When the clarification moves to a new session,
the connector preserves the saved input and rebuilds surrounding context and
attachments. If Mattermost rate-limits recipient lookups during the rebuild,
the connector defers posts with unresolved recipients to the next admission
pass. The saved clarification can be submitted during the rate limit. Later
recipient lookups wait until the server's `Retry-After` deadline, even if a
successful transfer or a new event wakes the thread sooner. Input from failed
or cancelled runs stays with the original run.

Deploy Mattermost connector v0.6.3 or newer before starting a core worker with
paused sandbox retention (Orpheus v0.7.0 or newer).
