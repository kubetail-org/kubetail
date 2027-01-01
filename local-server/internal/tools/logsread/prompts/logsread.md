## LogsRead

A read reaches whatever the cluster keeps of a log, whether or not Kubetail has read it before. It fills Kubetail's log cache as a view does, so a read over many containers or a wide range can run out of time: narrow it by node, grep, source or range.

The answer is a header, then one line per log line, oldest first, each starting with its timestamp and its stream. A line starting with `[` is Kubetail's, saying lines may be missing there. A line ending `… [N bytes cut]` was cut: to read it whole, put its printed timestamp in both `since` and `until` with `max_message_bytes: 0`. `No lines` with a range is a true answer: nothing in it matched.

The header's `request:` line is the read as it ran, under your keys: change those keys to change the read. The `page:` line prints three tokens, `none` for each the page has not. To read on, call LogsRead with `cursor` set to the `prev` token for older lines or the `next` token for newer ones. `follow` is the token for lines written since, on a window that is still live; a later page may hold a line stamped earlier than one already shown. Never build or change a token. A `notice:` line is something the page wants you to know, such as a stream it could not read.

`before` and `after` show context around the range, marked `[before]` and `[after]`, whatever the grep. It is around the range, not around each match. To read around one line, such as a match you found, put its printed timestamp in both `since` and `until` with `before: 10, after: 10` and no grep. A number of lines counts over every source merged by time: name one pod to see its own. It prints on the page that reaches that end of the range, `before` where `prev` is `none`, `after` where `next` and `follow` are: on a longer range, read on toward that end and send it with the `cursor`. A page read the other way, such as a `follow`, does not print `before` again. A `padding-short` notice says why a side has fewer lines than you asked for.

A page asked for more lines than fit one answer comes back with fewer: its `request:` line prints the `page_size` it ran with, and `next` or `prev` reads the rest.

A refusal is one JSON line: an `error` code, with the `field` or `source` to change, or a `message` saying why. Use `kubectl logs` in Bash for what LogsRead refuses.
