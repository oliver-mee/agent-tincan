# Carried patches

| Patch | Reason | Upstream status |
| --- | --- | --- |
| Orca provider, pinned at `3108a727a18ca1d1f74c2806a87963741b77c1bd` | Bot onboarding, fixed Home Chat webhook and optional exact-chat request and late-reply routing. | [#301](https://github.com/mvanhorn/agent-tincan/pull/301), pending at the pinned head. |
| Wake-only inbox instructions for verified Orca push setups | Avoid routine model inbox calls while keeping webhook and exact-claim handling and missed-unread recovery. | Local deploy patch; no upstream PR. |
