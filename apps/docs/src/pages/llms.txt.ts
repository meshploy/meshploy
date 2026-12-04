import type { APIRoute } from 'astro';
import { pages as allPages } from '../lib/markdown';

// llms.txt for AI tools: what the docs cover and where each page is, built
// from the pages themselves so it never lists one that is gone.
const SECTIONS: [prefix: string, title: string][] = [
	['', 'Getting started'],
	['guides/', 'Guides'],
	['concepts/', 'Concepts'],
	['cli/', 'CLI'],
	['api/', 'API'],
	['architecture/', 'Architecture'],
	['reference/', 'Reference'],
	['contributing/', 'Contributing'],
];

export const GET: APIRoute = async ({ site }) => {
	const pages = await allPages();
	const line = (p: (typeof pages)[number]) =>
		`- [${p.data.title}](${new URL(`/${p.id}.md`, site).href})${p.data.description ? ` - ${p.data.description}` : ''}`;
	// Getting started holds the top-level pages; every other section its folder.
	const inSection = (id: string, prefix: string) => (prefix ? id.startsWith(prefix) : !id.includes('/'));
	const out = [
		'# Meshploy documentation',
		'',
		'> How to install, use and run Meshploy, the open-source (Apache-2.0), self-hosted application platform that connects multiple servers over a private WireGuard network. Deploy and scale apps and databases, give every service its own HTTPS name, and manage it all via console, CLI, API or AI agents (MCP).',
		'',
		'Each page below links to its Markdown copy. Every page in one file is at https://docs.meshploy.com/llms-full.txt. The product site is https://meshploy.com, with its own llms.txt at https://meshploy.com/llms.txt.',
	];
	for (const [prefix, title] of SECTIONS) {
		const mine = pages.filter((p) => inSection(p.id, prefix));
		if (mine.length) out.push('', `## ${title}`, '', ...mine.map(line));
	}
	const rest = pages.filter((p) => !SECTIONS.some(([prefix]) => inSection(p.id, prefix)));
	if (rest.length) out.push('', '## Optional', '', ...rest.map(line));
	return new Response(out.join('\n') + '\n', { headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
};
