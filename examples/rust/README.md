# Rust example

Uses the official [`sentry`](https://docs.sentry.io/platforms/rust/) crate.

```bash
cd examples/rust
SENTRY_DSN='http://<public_key>@127.0.0.1:43123/<project_id>' cargo run
```

The program sends `ExampleError` and a panic. Both appear in Owlee with stack traces.
