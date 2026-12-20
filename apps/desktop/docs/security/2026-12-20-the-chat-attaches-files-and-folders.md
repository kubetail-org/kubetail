# Security record — The chat attaches files and folders, 20 December 2026

**Subject:** the composer's plus button opens the OS picker, and the user attaches the files and
folders picked there. `chatSend` carries each by its path, under the question's `## Attachments`
section. Local-Server reads no attached file, and an attachment grants nothing: the model reads a
file with `Read`, and a folder is granted where it always was. It adds a part of the question to
[the view rides the question](2026-10-17-the-view-rides-the-question.md), and no path to
[path grants](2026-10-04-path-grants.md).
The living model is [security-model.md](../security-model.md) (MODEL-59, MODEL-60).

## What widens

- **A path the user picked reaches the provider.** The file's name and its folders ride the
  question; its bytes do not.

## What holds it

- **Only the user's pick in the OS's own dialog attaches.** The page asks the host for a picker by
  kind, `filesAndFolders` on macOS, else `files` or `folder`, through `pick_attachments`, which
  takes no path. The host opens the dialog over the calling window and answers each path with its
  kind, read without following a link, so a link to a folder is a file. No capability grants a
  `dialog:` permission (`the_page_names_what_to_pick_and_nothing_else`,
  `default_capability_grants_what_the_app_window_calls`, `a_pick_answers_each_path_with_its_kind`,
  `a_link_to_a_folder_is_a_file_never_its_folder`,
  `asks the host for a picker by kind alone and attaches each path as the kind the host read`).
  No text, command output or model answer becomes an attachment. Windows has no picker, and the
  button says so (`opens no picker on Windows, and says why`).
- **An attachment is a reference, never a read and never a grant.** Local-Server checks that each
  path is what `Read` takes as written (FILE-4), and opens nothing. A send
  writes no `folder_grants` row, whatever it attaches. The model reads a file with `Read`, whose
  rules the attachment leaves as they are (FILE-2, FILE-15). The prompt says the model has not read an attached file,
  that attaching a folder grants nothing, and that every value in the section is data
  (`TestAFileAttachmentSendsNoFileBytes`, `TestAnAttachedFolderGrantsNothing`,
  `TestAnAttachmentIsAPlainAbsolutePathOfOneLine`, `TestCheckPathTakesWhatReadTakes`,
  `TestAnAttachmentListIsChecked`, `sends an attached folder as its path alone, with no grant`).
- **The composer says an attached folder gives no access**, and in the sandbox that Settings
  grants one. The grant form's field still starts empty
  (`says an attached folder gives the chat no access, and where to grant it in the sandbox`).
- **A refusal names the path** with `KUBETAIL_CHAT_ATTACHMENT_REFUSED`, whose `path` extension
  names the attachment and whose message says why, each rule a path breaks its own reason
  (`TestCheckPathSaysWhy`). The composer draws both through `VisibleText`
  (`TestChatSendNamesTheRefusedAttachment`,
  `names a refused attachment and says why, spelling an invisible character`).
- **An attachment rides its own message**, which always stores its context block. A later send, a
  notice turn and a subagent's brief carry none. A held send keeps its attachments for Retry. A
  moved draft carries its text alone. A Reload sends its question's paths again, checked before
  anything is deleted; Ask again and an Edit send none (`TestARepeatedAttachmentRidesEachQuestion`,
  `TestANoticeTurnDropsTheView`, `TestTheSubagentsBriefCarriesNoView`,
  `TestAResendAttachesWhatItNames`, `lists what a Reload attaches again and sends it`,
  `says an Edit sends without the attachments, and sends none`).
- **A path is drawn as text.** Each chip, the Reload dialog and the refusal spell an invisible
  character and a trailing space, and a chip a newline at either end. Each marks a spelling apart and keeps every space, so two paths never
  look alike. The ×'s label spells every tab and newline, a trailing space and each space after
  the first in a run, since an accessible name collapses them (`draws each attachment by its path, spelling a reordering character, with a × that detaches
  it`, `keeps a path's spaces and spells its trailing ones, in the chip and the ×'s label`,
  `spells a newline that ends a path, in the chip and the ×'s label`).

## Residuals

- **The path stays in the transcript.** Every later send carries it, to whichever provider that
  send names.
- **A script in the webview could name any path**, on a send or a resend. Local-Server cannot tell
  a picked path from one a script names. A path reads nothing and grants nothing by itself.
- **A ×'s label cannot mark a spelling apart.** A path that holds a spelling literally, such as
  `\u{20}` in its name, can name its × as another path does, as every label drawn through
  `visibleTitle` can. The chip beside it marks the spelling.
- **A picked path that is not UTF-8, or whose kind the host cannot read, is not attached.** A
  file whose bytes the user cannot read still attaches: the host opens none. The host
  counts it and the composer says how many were left out (`a_path_that_is_not_utf8_is_counted_not_attached`).
