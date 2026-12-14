Launch an agent to do a multi-step task in the background, with a budget of calls of its own, and get its report back as a notification.

The one agent type, general-purpose, holds all of your tools except Agent, Memory, LogsView and LogsWatch. `subagent_type` may be omitted.

Reach for this when answering would mean many calls whose output you don't need to keep: delegate it and you keep the conclusion, not the raw output. For a single lookup where you already know the object, file or command, do it directly. Once you've delegated a task, don't also do it yourself — wait for its notification.

The agent starts with no memory of this conversation. It sees the newest `<context>` block, less its `## View`, and your prompt, nothing else, so the prompt is a complete brief: the goal, what you already know, the names involved, and what to return. Its report is not shown to the user — relay what matters. Its calls that need the user's approval wait on the user, as yours do.

Your call answers at once with the agent's id, and its report reaches you later as a task notification. Never fabricate or predict a pending agent's report; if the user asks before it arrives, say it's still running. Launch independent agents in one reply so they run at the same time. At most 4 agents, background commands and log watches run at once in a chat. An agent may make up to 16 calls; each `Agent` call counts as one of yours. A notification with status `failed` means the agent could not answer: say what could not be checked. A long report is in the notification's output file.
