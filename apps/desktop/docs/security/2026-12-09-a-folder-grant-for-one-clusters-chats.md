# Security record — A folder grant for one cluster's chats, 9 December 2026

**Subject:** a third place for a folder grant, every chat on one cluster, beside a chat and every
chat on every cluster. `folder_grants` gains `cluster_id`; `folderGrant` and `folderRevoke` take an
optional `clusterID`; Settings › Folders picks the scope. This is a new grant path. What a grant
opens inside its folder does not change. The living model is
[security-model.md](../security-model.md) (SBX-42, SBX-43). →
[ADR](../adr/2026-12-09-grant-a-folder-to-every-chat-on-one-cluster.md)

## What changes

- **A run of a chat reads its chat's grants, then its cluster's, then every cluster's**
  (`foldergrants.ForRun`). The cluster is the chat's stored one, read from its row by the send
  (`sendCluster`), the notice turn and the turn itself, never the send's argument
  (`TestTheContextListsTheChatsClustersGrants`). A console command reads its picked cluster's
  grants, then every cluster's, as a chat there would
  (`TestAConsoleCommandOnAClusterReadsItsFolders`); one with no cluster, and the executable
  probe, read every cluster's alone.
- **A cluster's grant reaches no other cluster's chats**
  (`TestARunReadsTheChatsGrantsThenTheClustersThenEveryClusters`,
  `TestAChatsSessionReadsItsFoldersLive`).
- **A folder in two places takes the wider access**, as overlapping grants already resolve.

## What holds it

- **A grant is still the user's act alone.** The two mutations are sent from `FolderGrantForm`
  and Settings' Remove; no tool calls the service, and the approval request is unchanged.
- **Nothing widens a cluster's grant to every cluster.** An empty `clusterID` is refused
  `KUBETAIL_RECORD_NOT_FOUND` (`clusterPlace`), and a revoke names its place: a cluster's grant is
  revoked only through its cluster (`TestAClustersFolderGrantIsListedAndRemoved`,
  `TestAGrantIsRevokedOnlyInItsPlace`).
- **A place never names both a chat and a cluster**: the service refuses it with `ErrBadPlace`
  and the table's `CHECK` backs it (`TestAPlaceNamingAChatAndAClusterIsRefused`,
  `TestTheSettingsTablesHoldWhatTheirChecksAllow`).
- **A cluster's grants go with its record**, and a grant for a cluster that is gone or marked for
  deletion writes nothing (`TestAGrantForAClusterThatIsGoneIsRefused`). The record goes only when
  the user deletes it: a context that leaves the kubeconfig keeps its record, archived, and its
  grants. A record marked for deletion keeps its name until the teardown removes it; a context
  of that name, added back before or after, then gets a new record and no grant. A watch of a
  cluster's or a chat's grants reads them again when its record goes
  (`TestAClustersDeleteWakesAWatchOfItsGrants`, `TestDeleteTellsAWatchOfTheChatsFolderGrants`).
- Each grant is still checked when written and whenever read.

## What narrows

A user who needed a folder in one cluster's chats alone had to grant it always, opening it to
every cluster's sandboxed commands, or grant it in each chat. A cluster's grant is narrower than
the first and lasts across chats.

## Residuals

- **The denied-always list still does not reach inside a granted folder.** A Terraform folder's
  `terraform.tfstate`, `*.tfvars` and `.terraform/` are readable to every sandboxed command in a
  chat on that cluster. A cluster's grant limits which chats see them; it does not hide them.
- **A context name brought back keeps its grants.** A context removed from the kubeconfig and
  added again under the same name, while its record is not marked for deletion, reuses the record
  (`TestInsertClusterIfAbsentKeepsTheClaim`), so its grants apply even if the name now points at
  another environment. #1875 tracks asking the user when a cluster's server changes.
- Every caller of `ForRun`, `Stored` and `StoredIn` must pass the chat's stored cluster. One that
  passed another cluster would widen its run to that cluster's grants; the chat service's
  callers are pinned by the tests above.
