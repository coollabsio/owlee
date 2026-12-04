// Builds app/ the way a React Native release build with Hermes does, and
// writes the files that sentry-cli uploads:
//
//   node build.mjs <node_modules> <hermes-cli dir> <out dir>
//
// <node_modules> has metro and metro-source-map 0.83 and @sentry/react-native
// 8.38. <hermes-cli dir> has hermesc and hvm from hermes-cli-linux v0.13.0.
//
// 1. Metro bundles app/index.js with the @sentry/react-native serializer, which
//    injects the debug ID (withSentryConfig does the same).
// 2. hermesc compiles the bundle to bytecode with a source map, as the React
//    Native Gradle plugin does.
// 3. The two maps are composed as react-native/scripts/compose-source-maps.js
//    does, and the debug ID is copied as @sentry/react-native/scripts/copy-debugid.js
//    does.
// 4. hvm runs the bytecode, which prints the stack trace to stack.txt.
//
// Metro writes absolute source paths. They are made relative to app/, and a
// path in node_modules starts at node_modules/, so the output does not depend
// on where it was built.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const [nodeModules, hermesDir, outDir] = process.argv.slice(2).map((p) => path.resolve(p));
const require = createRequire(path.join(nodeModules, 'noop.js'));
const Metro = require('metro');
const { composeSourceMaps } = require('metro-source-map');
const { createSentryMetroSerializer } = require('@sentry/react-native/dist/js/tools/sentryMetroSerializer');

const appDir = path.join(path.dirname(new URL(import.meta.url).pathname), 'app');
fs.mkdirSync(outDir, { recursive: true });
const jsBundle = path.join(outDir, 'index.android.bundle.js');
const packagerMap = path.join(outDir, 'index.android.bundle.js.map');

const config = await Metro.loadConfig({ cwd: appDir, projectRoot: appDir, watchFolders: [nodeModules] }, {
  resolver: { nodeModulesPaths: [nodeModules] },
  serializer: { customSerializer: createSentryMetroSerializer() },
});
await Metro.runBuild(config, {
  entry: './index.js',
  out: jsBundle,
  platform: 'android',
  dev: false,
  minify: false,
  sourceMap: true,
  sourceMapUrl: 'index.android.bundle.map',
});

const packager = JSON.parse(fs.readFileSync(path.join(outDir, 'index.android.bundle.map'), 'utf8'));
packager.sources = packager.sources.map((source) => {
  if (!path.isAbsolute(source)) return source;
  const vendor = source.indexOf('/node_modules/');
  return vendor >= 0 ? source.slice(vendor + 1) : path.relative(appDir, source);
});
fs.writeFileSync(packagerMap, JSON.stringify(packager));
fs.rmSync(path.join(outDir, 'index.android.bundle.map'));

const bytecode = path.join(outDir, 'index.android.bundle');
execFileSync(path.join(hermesDir, 'hermesc'), ['-w', '-emit-binary', '-out', bytecode, jsBundle, '-O', '-output-source-map']);

const composed = composeSourceMaps([packager, JSON.parse(fs.readFileSync(bytecode + '.map', 'utf8'))]);
composed.debugId = packager.debugId;
composed.debug_id = packager.debugId;
fs.writeFileSync(bytecode + '.map', JSON.stringify(composed));

fs.writeFileSync(path.join(outDir, 'stack.txt'), execFileSync(path.join(hermesDir, 'hvm'), ['index.android.bundle'], { cwd: outDir }));
