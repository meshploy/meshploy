import { getCollection, type CollectionEntry } from 'astro:content';

// Every docs page as plain Markdown, for AI tools, which read it far better
// than the rendered page: /<page>.md, and all of them at /llms-full.txt.

export type Page = CollectionEntry<'docs'>;

/** The pages there are, without the home page and the 404. */
export async function pages(): Promise<Page[]> {
	return (await getCollection('docs'))
		.filter((p) => p.id !== 'index' && p.id !== '404')
		.sort((a, b) => a.id.localeCompare(b.id));
}

/** A page's Markdown: its title, its description, where it is, and its body
 * without the empty anchors the sync adds for links into a section. */
export function markdown(p: Page, site: URL | undefined): string {
	const body = (p.body ?? '')
		.replace(/<span id="[^"]*"><\/span>/g, '')
		.replace(/\n{3,}/g, '\n\n')
		.trim();
	const head = [`# ${p.data.title}`, ''];
	if (p.data.description) head.push(`> ${p.data.description}`, '');
	head.push(`Source: ${new URL(`/${p.id}/`, site).href}`, '');
	return head.join('\n') + '\n' + body + '\n';
}

export const text = (body: string) =>
	new Response(body, { headers: { 'Content-Type': 'text/markdown; charset=utf-8' } });
