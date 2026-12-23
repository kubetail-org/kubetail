# Ordered log reads

Answers [#2803](https://github.com/kubetail-org/kubetail/issues/2803).

Kubetail Desktop reads logs from many containers and shows them as one list. This work makes
that list trustworthy, then writes down what a user can count on.

Both steps share `wip/ordered-log-reads`. Step 2 is built after step 1 has landed there, since it
describes how the reads work once step 1 is done.

| Step | Spec | What it builds |
| --- | --- | --- |
| 1 | [Ordered reads](1-ordered-reads.md) | A page shows every line in time order or gives an error. A live tail tries a failing container again for two minutes, then stops |
| 2 | [The guarantees document](2-guarantees-document.md) | One document, in very simple language with examples, that says what each log feature does and what Kubetail promises |
