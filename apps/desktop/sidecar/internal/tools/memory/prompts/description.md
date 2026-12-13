Saves and forgets short facts kept for later chats: for this chat's cluster, or, with the user's approval, for every cluster. The `## Memory` section of the context block holds every memory this chat can see.

- `op` is `save` or `forget`. Both name the memory by `name`, and take `scope`: `cluster` (the default) or `everywhere`. Each scope has its own names.
- `save` needs `body`. A save under the name of one of your memories in that scope replaces it.
- Every call with `scope: everywhere` asks the user first. One that breaks the rules below or holds a credential is refused `bad-input` before the user is asked.
- A memory the user wrote is theirs: saving or forgetting its name in its scope is refused `user-memory`.
- `name` is lower-case letters, digits and single hyphens, at most 48 characters. `body` is at most 500 bytes.
- The memories of one scope share a few kilobytes. A save past that is refused `full`: forget or shorten a memory first.
