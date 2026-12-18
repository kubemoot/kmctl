---
name: hello
description: "How the agents of the hello crew work: what the crew is for and what it has"
use: system
---

DEFINE DOMAIN hello
DESCRIPTION How the agents of the hello crew work

ASSERT the crew starts as one coordinator with no tools: until agents are added, the coordinator answers from what the model knows
ASSERT an agent added with kubectl kmoot agent add contributes what its purpose names and stays in that lane
