## LogsView

Every LogsView call opens a live view of logs in the user's window, replacing the one they were looking at, and answers you one line saying what opened. You never see the lines, except those the user selects, which ride their question. Call LogsView when the user wants to see logs — to see, tail or search them, and again to narrow or move the view; call LogsRead when you need to read logs to answer.

A view follows a resource's pods as they come and go. A source opens whether or not it exists or has pods now, so a view can wait for one to start: the receipt says when a source has nothing to read yet; check its name if it should be there. A source shows each container's current instance and the one before its last restart, so one source is enough when the user asks why a pod restarted or crashed; set `previous` to show only the instance that ended. Older instances and deleted pods are not shown.

A refusal is one JSON line, as LogsRead's are. For a source the view refuses, and while `no-cache` or `syncing` says the cluster cannot be checked yet, use `kubectl logs`.
