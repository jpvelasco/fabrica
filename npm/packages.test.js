#!/usr/bin/env node
"use strict";

// The launcher's optionalDependencies, the platform package directories, and
// each package's os/cpu constraints must agree, or npm installs a package
// whose binary the launcher never resolves.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { platformPackage } = require("./run.js");

function readPackage(file) {
  return JSON.parse(fs.readFileSync(file, "utf8"));
}

const main = readPackage(path.join(__dirname, "package.json"));
const packagesDir = path.join(__dirname, "packages");

test("platform packages match the launcher's optional dependencies", () => {
  const names = fs.readdirSync(packagesDir).map((dir) => {
    const pkg = readPackage(path.join(packagesDir, dir, "package.json"));
    const [, platform, arch] = dir.match(/^fabrica-cli-([a-z0-9]+)-([a-z0-9]+)$/);
    assert.equal(pkg.name, platformPackage(platform, arch, main.optionalDependencies));
    assert.equal(pkg.version, main.optionalDependencies[pkg.name]);
    assert.deepEqual(pkg.os, [platform]);
    assert.deepEqual(pkg.cpu, [arch]);
    assert.deepEqual(pkg.files, ["bin/", "LICENSE", "THIRD_PARTY_NOTICES.txt"]);
    assert.ok(main.os.includes(platform) && main.cpu.includes(arch), `${dir} outside launcher os/cpu`);
    return pkg.name;
  });
  assert.deepEqual(names.sort(), Object.keys(main.optionalDependencies).sort());
});
// The postinstall download-and-extract path (including the Windows ZIP
// extraction that broke in #691) is gone for good: the binary ships inside the
// platform packages, so nothing may run at install time or unpack an archive.
test("the launcher has no install-time script", () => {
  for (const hook of ["preinstall", "install", "postinstall", "prepare"]) {
    assert.equal(main.scripts?.[hook], undefined, `launcher must not declare scripts.${hook}`);
  }
  assert.equal(main.binaryChecksums, undefined, "checksums belong to the registry integrity check now");
  assert.equal(fs.existsSync(path.join(__dirname, "install.js")), false, "npm/install.js must not come back");
});

test("no shipped npm source extracts an archive", () => {
  const extractors = /Expand-Archive|\bunzip\b|\btar\s+-?x|\.zip\b|\.tar\.gz\b|createGunzip|zlib\./;
  const shipped = ["run.js", "copy-binaries.js"];
  for (const file of shipped) {
    const src = fs.readFileSync(path.join(__dirname, file), "utf8");
    assert.doesNotMatch(src, extractors, `${file} references archive extraction`);
  }
});
