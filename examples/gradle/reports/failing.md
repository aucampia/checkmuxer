# Check runs for `./checks.sh`

What checkmuxer reported to the fake GitHub API while `./checks.sh` ran in
`examples/gradle`, as GitHub would show it. Written by `checkmuxer github fake`;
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
[ant:checkstyle] [ERROR] ./src/main/java/com/example/greeter/Greeter.java:26:39: Empty catch block. [EmptyCatchBlock]

FAILURE: Build failed with an exception.

* What went wrong:
Execution failed for task ':checkstyleMain' (registered by plugin 'org.gradle.checkstyle').
> A failure occurred while executing org.gradle.api.plugins.quality.internal.CheckstyleInvoker
   > Checkstyle rule violations were found. See the report at: file://./build/reports/checkstyle/main.html
     Checkstyle files with violations: 1
     Checkstyle violations by severity: [error:1]


* Try:
> Run with --scan to get full insights from a Build Scan (powered by Develocity).

BUILD FAILED in [duration]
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

FAILURE: Build failed with an exception.

* What went wrong:
Execution failed for task ':pmdMain' (registered by plugin 'org.gradle.pmd').
> A failure occurred while executing org.gradle.api.plugins.quality.internal.PmdInvoker
   > 1 PMD rule violations were found. See the report at: file://./build/reports/pmd/main.html

* Try:
> Run with --scan to get full insights from a Build Scan (powered by Develocity).

BUILD FAILED in [duration]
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
