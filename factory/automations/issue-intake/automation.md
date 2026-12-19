---
displayName: Issue intake
triggers:
  - provider: forgejo
    event: issue_opened
  - provider: forgejo
    event: issue_labeled
    filter:
      labels:
        in:
          - factory
x-homelab:
  priority: 1
---
Take the request in this issue through the factory. The issue is the run's
conversation: post questions, the spec and progress there.
