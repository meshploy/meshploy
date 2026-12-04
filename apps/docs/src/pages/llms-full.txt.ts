import type { APIRoute } from 'astro';
import { markdown, pages, text } from '../lib/markdown';

// Every docs page in one file, for an AI tool that reads the docs whole.
export const GET: APIRoute = async ({ site }) => {
	const all = (await pages()).map((p) => markdown(p, site));
	return text(['# Meshploy documentation, every page', '', ...all].join('\n---\n\n'));
};
