# Conditional writes

`Store.PutIfAbsent` creates an object only when the key is absent. When it returns `ErrAlreadyExists`, the backend reported that the key was occupied. If the response to a successful write was lost and the SDK retried, the object might be from the caller's own write. Callers that need to establish who wrote it can read the object back and check a writer-specific value.

S3 can return HTTP 409 `ConditionalRequestConflict` when an operation overlaps a conditional write. The caller can retry with a fresh reader. The error retains the S3 status and code.
