#!/usr/bin/env node
// Genera la configuración de Claude Code (.claude/) a partir de la de OpenCode (.opencode/).
// .opencode/ es la fuente de verdad: edita allí y vuelve a ejecutar `node scripts/sync-claude.mjs`.
//
// - .opencode/agent/*.md     -> .claude/agents/*.md   (frontmatter traducido al formato de Claude)
// - .opencode/commands/*.md  -> .claude/commands/*.md (el agente `primary` se asume en el hilo principal)
// - .opencode/skills/        -> .claude/skills         (symlink; SKILL.md es compatible)

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const src = path.join(root, ".opencode");
const out = path.join(root, ".claude");
const HEADER = "<!-- Generado por scripts/sync-claude.mjs desde .opencode/. No editar a mano. -->";

// OpenCode permission -> herramientas de Claude Code que se deben bloquear.
const DENY_MAP = {
  edit: ["Edit", "NotebookEdit"],
  write: ["Write"],
  task: ["Agent"],
  bash: ["Bash"],
  webfetch: ["WebFetch"],
};

function parse(file) {
  const text = fs.readFileSync(file, "utf8");
  const m = text.match(/^---\n([\s\S]*?)\n---\n?/);
  if (!m) throw new Error(`${file}: falta frontmatter`);
  const meta = {};
  let block = null;
  for (const line of m[1].split("\n")) {
    const top = line.match(/^([\w-]+):\s*(.*)$/);
    if (top) {
      block = top[2] === "" ? top[1] : null;
      meta[top[1]] = top[2] === "" ? {} : top[2];
      continue;
    }
    const nested = line.match(/^\s+([\w-]+):\s*(.*)$/);
    if (nested && block) meta[block][nested[1]] = nested[2];
  }
  return { meta, body: text.slice(m[0].length).replace(/^\n+/, "") };
}

const yamlStr = (s) => JSON.stringify(String(s).replace(/^["']|["']$/g, ""));

function writeFile(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
  console.log("escrito", path.relative(root, file));
}

function cleanGenerated(dir) {
  if (!fs.existsSync(dir)) return;
  for (const f of fs.readdirSync(dir)) {
    const p = path.join(dir, f);
    if (f.endsWith(".md") && fs.readFileSync(p, "utf8").includes(HEADER)) fs.unlinkSync(p);
  }
}

// --- Agentes ---------------------------------------------------------------
const agentDir = path.join(src, "agent");
const agents = {};
cleanGenerated(path.join(out, "agents"));
for (const f of fs.readdirSync(agentDir).filter((f) => f.endsWith(".md")).sort()) {
  const name = path.basename(f, ".md");
  const { meta, body } = parse(path.join(agentDir, f));
  agents[name] = { meta, body };

  const deny = Object.entries(meta.permission || {})
    .filter(([, v]) => v === "deny")
    .flatMap(([k]) => DENY_MAP[k] || []);

  let description = meta.description;
  if (meta.mode === "primary") {
    description +=
      " Agente principal: úsalo con `claude --agent " + name +
      "` o mediante los comandos /investor-*; como subagente no puede delegar en otros agentes.";
  }

  const fm = [`name: ${name}`, `description: ${yamlStr(description)}`];
  if (deny.length) fm.push(`disallowedTools: ${[...new Set(deny)].join(", ")}`);
  if (meta.model) fm.push(`model: ${meta.model}`);

  writeFile(path.join(out, "agents", f), `---\n${fm.join("\n")}\n---\n${HEADER}\n\n${body}`);
}

// --- Comandos --------------------------------------------------------------
const cmdDir = path.join(src, "commands");
cleanGenerated(path.join(out, "commands"));
for (const f of fs.readdirSync(cmdDir).filter((f) => f.endsWith(".md")).sort()) {
  const { meta, body } = parse(path.join(cmdDir, f));
  const fm = [`description: ${yamlStr(meta.description)}`];
  if (meta.model) fm.push(`model: ${meta.model}`);

  let preamble = "";
  const agent = meta.agent && agents[meta.agent];
  if (agent) {
    preamble =
      `Asume el rol del agente \`${meta.agent}\` durante toda esta tarea: lee ` +
      `\`.opencode/agent/${meta.agent}.md\` y sigue sus instrucciones (si esta sesión ya se inició con ` +
      `\`claude --agent ${meta.agent}\`, no hace falta leerlo). Cuando esas instrucciones indiquen delegar ` +
      `en un especialista (\`investor-business-quality\`, \`investor-valuation\`, \`investor-target-consensus\`, ` +
      `\`investor-risk-killer\`, \`investor-tactical\`), usa la herramienta Agent con ese \`subagent_type\`; ` +
      `cuando indiquen cargar un skill, usa la herramienta Skill.\n\n`;
  } else if (meta.agent) {
    preamble = `Delega esta tarea en el subagente \`${meta.agent}\` con la herramienta Agent.\n\n`;
  }

  writeFile(path.join(out, "commands", f), `---\n${fm.join("\n")}\n---\n${HEADER}\n\n${preamble}${body}`);
}

// --- Skills ----------------------------------------------------------------
const skillsLink = path.join(out, "skills");
const target = path.join("..", ".opencode", "skills");
let existing = null;
try { existing = fs.readlinkSync(skillsLink); } catch {}
if (existing !== target) {
  if (fs.existsSync(skillsLink) && existing === null) {
    throw new Error(".claude/skills existe y no es un symlink; muévelo antes de sincronizar");
  }
  if (existing !== null) fs.unlinkSync(skillsLink);
  fs.symlinkSync(target, skillsLink, "dir");
  console.log("symlink .claude/skills ->", target);
}
