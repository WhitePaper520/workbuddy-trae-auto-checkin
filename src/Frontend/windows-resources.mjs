import { readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { Resvg } from "@resvg/resvg-js";

const [out, version] = process.argv.slice(2);
const numericVersion = version.split("-")[0] + ".0";
mkdirSync(out, { recursive: true });
const svg = readFileSync("public/mark.svg");
const icons = [256, 128, 96, 64, 48, 40, 32, 24, 20, 16].map(width => {
  const name = `icon-${width}.png`;
  const image = new Resvg(svg, { fitTo: { mode: "width", value: width } });
  writeFileSync(join(out, name), image.render().asPng());
  return name;
});
for (const app of ["CheckinPulse", "checkinpulse-cli"]) {
  const resources = {
    RT_GROUP_ICON: { "#3": { "0000": icons } },
    RT_VERSION: { "#1": { "0000": {
      fixed: { file_version: numericVersion, product_version: numericVersion },
      info: { "0409": {
        FileDescription: app, InternalName: app, OriginalFilename: app + ".exe",
        ProductName: "CheckinPulse", FileVersion: version, ProductVersion: version,
      } },
    } } },
    RT_MANIFEST: { "#1": { "0409": {
      identity: { name: app, version: numericVersion },
      "minimum-os": "win10", "execution-level": "as invoker",
      "dpi-awareness": "per monitor v2", "use-common-controls-v6": true,
      "long-path-aware": true,
    } } },
  };
  writeFileSync(join(out, app + ".json"), JSON.stringify(resources));
}
