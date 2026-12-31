// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
	site: 'https://aimux.ai',
	integrations: [
		starlight({
			title: 'aimux',
			logo: { src: './src/assets/aimux-mark.svg' },
			description: 'Every coding agent on your machine in one place, with what it did, what it cost, and whether it was good.',
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/zanetworker/aimux' }],
			customCss: ['./src/styles/custom.css'],
			expressiveCode: { defaultProps: { frame: 'none' } },
			sidebar: [
				{ label: 'Home', link: '/' },
				{ label: 'Get started', slug: 'getting-started' },
				{
					label: 'See and judge',
					items: [
						{ label: 'Dashboard', slug: 'guides/web-dashboard' },
						{ label: 'Trace a session', slug: 'guides/tracing' },
						{ label: 'Session timeline', slug: 'guides/session-timeline' },
						{ label: 'Cost and budgets', slug: 'guides/cost-tracking' },
						{ label: 'Export to MLflow', slug: 'guides/mlflow-integration' },
						{ label: 'Evals from your corrections', slug: 'guides/evals' },
					],
				},
				{
					label: 'Run agents',
					items: [
						{ label: 'Launch an agent', slug: 'guides/launch-modes' },
						{ label: 'Profiles', slug: 'guides/profiles' },
						{ label: 'Chat with a session', slug: 'guides/chat' },
						{ label: 'Hand issues to agents', slug: 'guides/agent-tasks' },
						{ label: 'Google Tasks', slug: 'guides/tasks' },
						{ label: 'Recurring jobs', slug: 'guides/jobs' },
						{ label: 'Notifications', slug: 'guides/notifications' },
					],
				},
				{
					label: 'Go remote',
					items: [
						{ label: 'Your phone', slug: 'guides/remote-access' },
						{ label: 'OpenShell sandboxes', slug: 'guides/remote-sandboxes' },
					],
				},
				{
					label: 'Services',
					items: [
						{ label: 'Inference proxy', slug: 'guides/inference-proxy' },
						{ label: 'Parts and engines', slug: 'guides/parts' },
						{ label: 'MCP proxy', slug: 'guides/mcp-proxy' },
						{ label: 'Servers and secrets', slug: 'guides/servers' },
						{ label: 'Upgrade services', slug: 'guides/upgrading-services' },
						{ label: 'Troubleshooting', slug: 'guides/troubleshooting' },
					],
				},
				{
					label: 'Extend',
					items: [
						{ label: 'For agents and scripts', slug: 'guides/agent-usage' },
						{ label: 'Plugins', slug: 'guides/plugins' },
						{ label: 'Add a provider', slug: 'advanced/adding-a-provider' },
					],
				},
				{
					label: 'Reference',
					collapsed: true,
					items: [
						{ label: 'Configuration', slug: 'configuration' },
						{ label: 'Keybindings', slug: 'reference/tui-keybindings' },
						{ label: 'Dashboard', slug: 'reference/web-dashboard' },
						{ label: 'Cost', slug: 'reference/cost-tracking' },
						{ label: 'Launch', slug: 'reference/launch-modes' },
						{ label: 'Agent tasks', slug: 'reference/agent-tasks' },
						{ label: 'Profiles', slug: 'reference/profiles' },
						{ label: 'Remote access', slug: 'reference/remote-access' },
						{ label: 'Sandboxes', slug: 'reference/remote-sandboxes' },
						{ label: 'Parts', slug: 'reference/parts' },
						{ label: 'MCP proxy', slug: 'reference/mcp-proxy' },
						{ label: 'Upgrades', slug: 'reference/upgrading-services' },
						{ label: 'Troubleshooting', slug: 'reference/troubleshooting' },
						{ label: 'Agent usage', slug: 'reference/agent-usage' },
						{ label: 'Plugins', slug: 'reference/plugins' },
					],
				},
				{
					label: 'Contributors',
					collapsed: true,
					items: [
						{ label: 'Kubernetes quickstart', slug: 'advanced/k8s-quickstart' },
						{ label: 'Profile to sandbox', slug: 'advanced/profile-to-sandbox' },
						{ label: 'Model proxy channels', slug: 'advanced/model-proxy-channels' },
					],
				},
			],
		}),
	],
});
