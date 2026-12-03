---
type: added
---
API token scopes `agents`, `domains`, `members:write` and `workspace:delete`, so a token can set up a workspace without a browser

- `agents` lists, creates, renames and deletes agents and rotates their tokens, and create and rotate return the agent's token. `domains` lists, adds, verifies and removes domains and needs a token without a resource limit. `status:write` tests a monitor before it is saved, `insights:delete` resets a site's analytics, `members:write` invites people and changes roles, and `workspace:delete` deletes the workspace; only the workspace owner can choose it
