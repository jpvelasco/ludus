#!/usr/bin/env node
"use strict";

// The launcher's optionalDependencies, the platform package directories, and
// each package's os/cpu constraints must agree, or npm installs a package
// whose binary the launcher never resolves.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

function readPackage(file) {
  return JSON.parse(fs.readFileSync(file, "utf8"));
}

const main = readPackage(path.join(__dirname, "package.json"));
const packagesDir = path.join(__dirname, "packages");

test("platform packages match the launcher's optional dependencies", () => {
  const dirs = fs.readdirSync(packagesDir).sort();
  assert.deepEqual(dirs, Object.keys(main.optionalDependencies).sort());

  for (const dir of dirs) {
    const pkg = readPackage(path.join(packagesDir, dir, "package.json"));
    const [, pkgOs, arch] = dir.match(/^ludus-cli-([a-z0-9]+)-([a-z0-9]+)$/);
    const platform = pkgOs === "windows" ? "win32" : pkgOs;
    assert.equal(pkg.name, dir);
    assert.equal(pkg.version, main.optionalDependencies[dir]);
    assert.deepEqual(pkg.os, [platform]);
    assert.deepEqual(pkg.cpu, [arch]);
    assert.deepEqual(pkg.files, ["bin/", "LICENSE", "THIRD_PARTY_NOTICES.txt"]);
    assert.ok(main.os.includes(platform) && main.cpu.includes(arch), `${dir} outside launcher os/cpu`);
  }
});
// Regression guard for #867: the launcher must never go back to downloading and
// unpacking an archive at install time (the Windows ZIP path broke repeatedly).
test("the launcher has no install-time scripts or install.js", () => {
  for (const hook of ["preinstall", "install", "postinstall", "prepare"]) {
    assert.equal(main.scripts?.[hook], undefined, `scripts.${hook} must not exist`);
  }
  assert.equal(fs.existsSync(path.join(__dirname, "install.js")), false);
  assert.equal(main.binaryChecksums, undefined, "checksums are no longer embedded");
});

test("no shipped npm source downloads or extracts an archive", () => {
  const forbidden = /Expand-Archive|\bunzip\b|\btar\b|\bAdmZip\b|require\(["']https?["']\)|require\(["']node:https?["']\)/;
  const sources = fs
    .readdirSync(__dirname)
    .filter((f) => f.endsWith(".js") && !f.endsWith(".test.js"));
  assert.ok(sources.includes("run.js"));
  for (const file of sources) {
    const text = fs.readFileSync(path.join(__dirname, file), "utf8");
    assert.doesNotMatch(text, forbidden, `${file} reintroduces an install-time download or extraction path`);
  }
});

test("the launcher ships only the files it needs", () => {
  assert.deepEqual(main.files, ["run.js", "LICENSE", "THIRD_PARTY_NOTICES.txt"]);
});
