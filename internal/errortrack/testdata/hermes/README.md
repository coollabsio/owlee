A React Native release build with Hermes, for `hermes_test.go`.

- `app/` is the source. `build.mjs` bundles it with Metro 0.83 and the @sentry/react-native 8.38 serializer, compiles it with `hermesc` of hermes-cli-linux v0.13.0, composes the maps, and runs the bytecode with `hvm`, which wrote `stack.txt`. Its header comment has the steps and arguments.
- `sentry-cli-bundle.zip` is the artifact bundle that `sentry-cli react-native gradle --bundle index.android.bundle --sourcemap index.android.bundle.map` (sentry-cli 3.8.2) sent to Owlee, captured at the chunk upload. sentry-cli rewrites the map: it drops `debug_id`, `x_google_ignoreList` and `x_hermes_function_offsets`, and keeps `debugId` and `x_facebook_sources`.
- `metro-symbolicate index.android.bundle.map < stack.txt` gives the files, lines and functions that the test expects.
