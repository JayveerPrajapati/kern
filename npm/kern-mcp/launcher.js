#!/usr/bin/env node
"use strict";

// NPX launcher for kern-mcp.
//
// Resolution order:
//   1. KERN_MCP_BIN env override
//   2. a cached release binary under ~/.kern/npm/<tag>/kern-<os>-<arch>/
//   3. kern-mcp on PATH
//   4. download + SHA256-verify the matching GitHub release archive into the
//      cache, then run it. The archive also bundles kern-accel when built for
//      the platform; it sits next to kern-mcp so kern discovers it
//      automatically.

const { spawn, spawnSync } = require("child_process");
const crypto = require("crypto");
const fs = require("fs");
const os = require("os");
const path = require("path");

const pkg = require("./package.json");

const REPO = "JayveerPrajapati/kern";
const version = process.env.KERN_VERSION || `v${pkg.version}`;

function platformAsset() {
  const osMap = { win32: "windows", darwin: "darwin", linux: "linux" };
  const archMap = { x64: "amd64", arm64: "arm64" };
  const goos = osMap[process.platform];
  const goarch = archMap[process.arch];
  if (!goos || !goarch) {
    throw new Error(`unsupported platform ${process.platform}/${process.arch}`);
  }
  return { goos, goarch };
}

function binaryName() {
  const ext = process.platform === "win32" ? ".exe" : "";
  return {
    server: `kern-mcp${ext}`,
    accel: `kern-accel${ext}`,
  };
}

function cacheRoot() {
  if (process.env.KERN_CACHE_DIR) return process.env.KERN_CACHE_DIR;
  return path.join(os.homedir(), ".kern", "npm");
}

function executable(p) {
  if (!fs.existsSync(p)) return false;
  if (process.platform !== "win32") {
    try {
      fs.accessSync(p, fs.constants.X_OK);
    } catch {
      return false;
    }
  }
  return fs.statSync(p).isFile();
}

function findOnPath(name) {
  const dirs = (process.env.PATH || "").split(path.delimiter);
  for (const dir of dirs) {
    if (!dir) continue;
    const candidate = path.join(dir, name);
    if (executable(candidate)) return candidate;
  }
  return null;
}

function cachedDir() {
  const { goos, goarch } = platformAsset();
  return path.join(cacheRoot(), version, `kern-${goos}-${goarch}`);
}

function resolveBinary() {
  const names = binaryName();
  if (process.env.KERN_MCP_BIN && executable(process.env.KERN_MCP_BIN)) {
    return process.env.KERN_MCP_BIN;
  }
  const cached = path.join(cachedDir(), names.server);
  if (executable(cached)) return cached;
  const onPath = findOnPath(names.server);
  if (onPath) return onPath;
  return download();
}

function httpsGet(url, redirects = 0) {
  return new Promise((resolve, reject) => {
    if (redirects > 5) {
      reject(new Error(`too many redirects fetching ${url}`));
      return;
    }
    const req = require("https").get(
      url,
      { headers: { "User-Agent": `kern-mcp/${pkg.version}`, Accept: "*/*" } },
      (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          res.resume();
          const next = new URL(res.headers.location, url).toString();
          httpsGet(next, redirects + 1).then(resolve, reject);
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(new Error(`GET ${url} failed with HTTP ${res.statusCode}`));
          return;
        }
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => resolve(Buffer.concat(chunks)));
        res.on("error", reject);
      }
    );
    req.on("error", reject);
    req.setTimeout(120000, () => {
      req.destroy(new Error(`timeout fetching ${url}`));
    });
  });
}

async function download() {
  const { goos, goarch } = platformAsset();
  const names = binaryName();
  const ext = goos === "windows" ? "zip" : "tar.gz";
  const archiveName = `kern-${goos}-${goarch}.${ext}`;
  const baseUrl = `https://github.com/${REPO}/releases/download/${version}`;

  process.stderr.write(
    `kern-mcp: downloading ${archiveName} (${version})...\n`
  );

  const [archive, checksums] = await Promise.all([
    httpsGet(`${baseUrl}/${archiveName}`),
    httpsGet(`${baseUrl}/SHA256SUMS`).catch(() => null),
  ]);

  if (checksums) {
    const line = checksums
      .toString("utf8")
      .split(/\r?\n/)
      .find((l) => l.trim().endsWith(` ${archiveName}`));
    if (!line) {
      throw new Error(`SHA256SUMS does not list ${archiveName}`);
    }
    const expected = line.trim().split(/\s+/)[0].toLowerCase();
    const actual = crypto.createHash("sha256").update(archive).digest("hex");
    if (actual !== expected) {
      throw new Error(
        `SHA256 mismatch for ${archiveName}: expected ${expected}, got ${actual}`
      );
    }
  }

  const dest = cachedDir();
  fs.mkdirSync(dest, { recursive: true });
  const archivePath = path.join(dest, archiveName);
  fs.writeFileSync(archivePath, archive);

  let res;
  if (goos === "windows") {
    const ps = `Expand-Archive -LiteralPath '${archivePath.replace(
      /'/g,
      "''"
    )}' -DestinationPath '${dest.replace(/'/g, "''")}' -Force`;
    res = spawnSync(
      "powershell.exe",
      ["-NoProfile", "-NonInteractive", "-Command", ps],
      { stdio: "inherit" }
    );
  } else {
    res = spawnSync("tar", ["-xzf", archivePath, "-C", dest], {
      stdio: "inherit",
    });
  }
  fs.rmSync(archivePath, { force: true });
  if (res.error || res.status !== 0) {
    throw new Error(`failed to extract ${archiveName}`);
  }

  const bin = path.join(dest, names.server);
  if (!executable(bin)) {
    throw new Error(`expected ${names.server} inside ${archiveName}`);
  }
  return bin;
}

async function main() {
  let bin;
  try {
    bin = await resolveBinary();
  } catch (err) {
    console.error(`kern-mcp: ${err.message || err}`);
    console.error(
      `Install manually from https://github.com/${REPO}/releases or via Homebrew:\n` +
        `  brew install JayveerPrajapati/tap/kern`
    );
    process.exit(1);
  }

  // kern-accel is the required Rust sidecar (KERN_ACCEL=0 bypasses).
  const accelBypass =
    process.env.KERN_ACCEL === "0" || process.env.KERN_ACCEL_DISABLE === "1";
  const accelName = binaryName().accel;
  const siblingAccel = path.join(path.dirname(bin), accelName);
  if (!accelBypass && !executable(siblingAccel) && !findOnPath(accelName)) {
    console.error(
      `kern-mcp: required sidecar ${accelName} not found next to ${bin} or on PATH (set KERN_ACCEL=0 to bypass).`
    );
    process.exit(1);
  }
  const child = spawn(bin, process.argv.slice(2), { stdio: "inherit" });
  child.on("error", (err) => {
    console.error(`kern-mcp: failed to start ${bin}: ${err.message}`);
    process.exit(1);
  });
  child.on("exit", (code, signal) => {
    if (signal) {
      process.kill(process.pid, signal);
      return;
    }
    process.exit(code === null ? 1 : code);
  });
}

main();
