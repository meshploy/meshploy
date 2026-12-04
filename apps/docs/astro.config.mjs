// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import { pluginCollapsibleSections } from '@expressive-code/plugin-collapsible-sections';

export default defineConfig({
	site: 'https://docs.meshploy.com',
	build: {
		assets: 'assets',
	},
	// A page starts loading when its link is hovered or focused, so the click
	// that follows lands on it almost at once. On hover, not in view: the
	// sidebar shows dozens of links, and fetching each would load most of the
	// site with every page.
	prefetch: { prefetchAll: true, defaultStrategy: 'hover' },
	integrations: [
		starlight({
			// Long prompts are shown as a few lines with the rest behind a
			// click, so a page of instructions does not push everything else
			// off the screen.
			expressiveCode: {
				plugins: [pluginCollapsibleSections()],
			},
			title: 'Meshploy Docs',
			description: 'Documentation for Meshploy, the open-source, self-hosted application platform that connects multiple servers over a private WireGuard network.',
			logo: {
				dark: './src/assets/logo.svg',
				light: './src/assets/logo-light.svg',
				replacesTitle: false,
				href: 'https://meshploy.com',
			},
			favicon: '/favicon.svg',
			components: {
				SiteTitle: './src/components/SiteTitle.astro',
				ThemeProvider: './src/components/ThemeProvider.astro',
				ThemeSelect: './src/components/ThemeSelect.astro',
			},
			social: [
				{ icon: 'github', label: 'GitHub', href: 'https://github.com/meshploy/meshploy' },
			],
			sidebar: [
				{
					label: 'Getting Started',
					items: [
						{ label: 'Introduction', slug: 'introduction' },
						{ label: 'Self-hosting', slug: 'self-hosting' },
					],
				},
				{
					// How Meshploy is used: packages/help's topics, the same
					// text as the console's help drawer.
					label: 'Concepts',
					items: [{ autogenerate: { directory: 'concepts' } }],
				},
				{
					label: 'Guides',
					items: [
						{ label: 'Deploy your first application', slug: 'guides/deploy-first-application' },
						{ label: 'Node roles & build placement', slug: 'guides/node-roles-and-build-placement' },
						{ label: 'Route an existing service', slug: 'guides/route-existing-service' },
						{ label: 'Domains & TLS', slug: 'guides/domains-and-tls' },
						{ label: 'Scoped agent access', slug: 'guides/scoped-agent-access' },
						{ label: 'Database backup & restore', slug: 'guides/database-backup-and-restore' },
					],
				},
				{
					label: 'Architecture',
					items: [
						{ label: 'How it works', slug: 'architecture/how-it-works' },
						{ label: 'Design decisions', slug: 'architecture/design-decisions' },
					],
				},
				{
					// Lookup material.
					label: 'Reference',
					items: [
						{ label: 'CLI', slug: 'cli/reference' },
						{ label: 'API', slug: 'api/reference' },
						{ label: 'Database schema', slug: 'reference/database' },
					],
				},
				{
					label: 'Contributing',
					items: [
						{ label: 'Contributing guide', slug: 'contributing/guide' },
						{ label: 'Security policy', slug: 'contributing/security' },
						{ label: 'Roadmap', slug: 'contributing/roadmap' },
					],
				},
			],
			customCss: ['./src/styles/custom.css'],
			// Fetched at once rather than after the CSS that names it, so the
			// fallback shows for as short a time as possible.
			head: [
				{ tag: 'link', attrs: { rel: 'preload', href: '/fonts/Manrope-variable.woff2', as: 'font', type: 'font/woff2', crossorigin: '' } },
			],
		}),
	],
});
