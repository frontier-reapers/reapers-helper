// Reproducible build of dist/fitting-preview.bundle.js from pinned inputs (package.json + package-lock.json).
// The only source transform: three's Math.random()-based generateUUID is replaced with the Web Crypto API
// (unbiased, CSPRNG). The build fails if three changes shape so the patch no longer applies.
import { readFile } from "node:fs/promises";
import { build } from "esbuild";

const UUID_PATCH = `function generateUUID() {
	if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
	const b = crypto.getRandomValues(new Uint8Array(16));
	b[6] = b[6] & 15 | 64;
	b[8] = b[8] & 63 | 128;
	return \`\${_lut[b[0]]}\${_lut[b[1]]}\${_lut[b[2]]}\${_lut[b[3]]}-\${_lut[b[4]]}\${_lut[b[5]]}-\${_lut[b[6]]}\${_lut[b[7]]}-\${_lut[b[8]]}\${_lut[b[9]]}-\${_lut[b[10]]}\${_lut[b[11]]}\${_lut[b[12]]}\${_lut[b[13]]}\${_lut[b[14]]}\${_lut[b[15]]}\`;
}`;

const secureUuid = {
  name: "secure-uuid",
  setup(b) {
    b.onLoad({ filter: /three[\\/]build[\\/]three\.core\.js$/ }, async ({ path }) => {
      const src = await readFile(path, "utf8");
      const patched = src.replace(/function generateUUID\(\) \{[\s\S]*?\n\}\n/, UUID_PATCH + "\n");
      if (patched === src) throw new Error("generateUUID patch did not apply; review the three upgrade");
      return { contents: patched, loader: "js" };
    });
  },
};

await build({
  entryPoints: ["preview-src.js"],
  bundle: true,
  minify: true,
  format: "iife",
  legalComments: "eof",
  outfile: "dist/fitting-preview.bundle.js",
  plugins: [secureUuid],
  logLevel: "info",
});
