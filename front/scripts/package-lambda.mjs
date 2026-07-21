import { chmod, cp, mkdir, rm } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const projectDir = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "..",
);
const outputDir = path.join(projectDir, ".lambda");

await rm(outputDir, { recursive: true, force: true });
await mkdir(outputDir, { recursive: true });

await cp(path.join(projectDir, ".next", "standalone"), outputDir, {
  recursive: true,
});
await mkdir(path.join(outputDir, ".next"), { recursive: true });
await cp(
  path.join(projectDir, ".next", "static"),
  path.join(outputDir, ".next", "static"),
  { recursive: true },
);
await cp(path.join(projectDir, "public"), path.join(outputDir, "public"), {
  recursive: true,
});
await cp(path.join(projectDir, "run.sh"), path.join(outputDir, "run.sh"));
await chmod(path.join(outputDir, "run.sh"), 0o755);

console.log(`Lambda artifact created at ${outputDir}`);
