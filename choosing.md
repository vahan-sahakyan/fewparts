# Five questions before you add a tool

Known patterns are worth using. Adopting one without thinking is not. Ask these first, in writing.

1. **Is it a known pattern?** Something people have run for years, with failures that are written down. It is also what language models know well.
2. **What is the smallest form that works?** A table before a queue. A timer before a scheduler. A loop before a platform.
3. **How much of it will you use?** If the answer is a tenth, you still run, update and debug all of it.
4. **Will it hold still?** Look at how often it breaks its users, not at how popular it is. If it moves fast, stay on one version and keep it at the edge.
5. **How do you leave?** Name the files you would change. If the answer is "most of them", put an interface in front, or pick something else.

Two or more bad answers mean: not yet.

## The tools in this repository

| Tool | Known | Smallest form | Share used | Holds still | Easy to leave |
|---|---|---|---|---|---|
| SQLite | yes | yes | most | yes | yes, one file |
| systemd | yes | yes | some, but it is already installed | yes | yes |
| OpenAI-style chat API | yes | yes | one call | mostly | yes, one file |
| llama.cpp | yes | yes | some | **no**, it changes daily | yes, behind the API |
| Caddy | yes | yes | some | yes | yes, three lines |
| Chromium | yes | **no**, so only for pages that need it | little | mostly | yes, two files |
| PostgreSQL | yes | **no**, until you need it | some | yes | yes, one file |
| Kubernetes | yes | **no**, for a few services | little | mostly | **partly** |

The answers are opinions. The point is to have them before the tool is in.

## Then measure

Write down the memory, the time, and what happened when you killed it. Say on which machine.
A number without its machine is a guess, and this repository marks its guesses.
