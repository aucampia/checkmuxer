# Check runs for `./checks.sh`

What checkmuxer reported to the fake GitHub API while `./checks.sh` ran in
`examples/maven`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 1, and made 5 check runs: ✅ 3 success, ❌ 2 failure.

## ✅ build

- `id`: *set*
- `name`: `build`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: build: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## ❌ checkstyle

- `id`: *set*
- `name`: `checkstyle`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: checkstyle: failure
- `output.annotations[]`: failure at `src/main/java/com/example/greeter/Greeter.java` line 26: Empty catch block.

`output.summary`:

Exit code 1 after [duration]. 1 finding: 1 failure.

`output.text`:

- **failure** `com.puppycrawl.tools.checkstyle.checks.blocks.EmptyCatchBlockCheck` file:./src/main/java/com/example/greeter/Greeter.java:26: Empty catch block.


The tail of the output:

```
[ERROR] src/main/java/com/example/greeter/Greeter.java:[26,39] (blocks) EmptyCatchBlock: Empty catch block.
[ERROR] Failed to execute goal org.apache.maven.plugins:maven-checkstyle-plugin:3.6.0:check (default-cli) on project greeter: You have 1 Checkstyle violation. -> [Help 1]
[ERROR] 
[ERROR] To see the full stack trace of the errors, re-run Maven with the -e switch.
[ERROR] Re-run Maven using the -X switch to enable full debug logging.
[ERROR] 
[ERROR] For more information about the errors and possible solutions, please read the following articles:
[ERROR] [Help 1] http://cwiki.apache.org/confluence/display/MAVEN/MojoFailureException
```


## ✅ package

- `id`: *set*
- `name`: `package`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: package: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## ❌ pmd

- `id`: *set*
- `name`: `pmd`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: pmd: failure
- `output.annotations[]`: warning at `src/main/java/com/example/greeter/Greeter.java` line 26: Avoid empty catch blocks

`output.summary`:

Exit code 1 after [duration]. 1 finding: 1 warning.

`output.text`:

- **warning** `EmptyCatchBlock` file://./src/main/java/com/example/greeter/Greeter.java:26: Avoid empty catch blocks


The tail of the output:

```
[ERROR] Failed to execute goal org.apache.maven.plugins:maven-pmd-plugin:3.28.0:check (default-cli) on project greeter: PMD 7.17.0 has found 1 violation. For more details see: ./target/pmd.xml -> [Help 1]
[ERROR] 
[ERROR] To see the full stack trace of the errors, re-run Maven with the -e switch.
[ERROR] Re-run Maven using the -X switch to enable full debug logging.
[ERROR] 
[ERROR] For more information about the errors and possible solutions, please read the following articles:
[ERROR] [Help 1] http://cwiki.apache.org/confluence/display/MAVEN/MojoFailureException
```


## ✅ test

- `id`: *set*
- `name`: `test`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: test: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## 🔍 Code scanning upload from checkstyle

- `commit_sha`: `0000000000000000000000000000000000000000`
- `ref`: `refs/heads/main`
- `checkout_uri`: file://.
- `tool_name`: checkstyle
- `results[]`: error `com.puppycrawl.tools.checkstyle.checks.blocks.EmptyCatchBlockCheck` at `file:./src/main/java/com/example/greeter/Greeter.java` line 26: Empty catch block.

## 🔍 Code scanning upload from pmd

- `commit_sha`: `0000000000000000000000000000000000000000`
- `ref`: `refs/heads/main`
- `checkout_uri`: file://.
- `tool_name`: pmd
- `results[]`: warning `EmptyCatchBlock` at `file://./src/main/java/com/example/greeter/Greeter.java` line 26: Avoid empty catch blocks

## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [build](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [package](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test](https://github.com/octo/example/runs/[id]): success in [duration]
- ❌ [checkstyle](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [pmd](https://github.com/octo/example/runs/[id]): failure in [duration]
