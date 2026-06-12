import type { ComponentType } from 'react';

import {
    useFlowQuery,
    useFlowTemplateQuery,
    useKnowledgeDocumentQuery,
    useSettingsProvidersQuery,
} from '@/graphql/types';

import { apolloTitle } from './apollo-title';
import { formatPromptId } from './format-prompt-id';
import { type RouteParams } from './render-title';

export interface RouteTitleHandle {
    title: TitleResolver;
}

export type TitleResolver = ((params: RouteParams) => string) | ComponentType<{ params: RouteParams }> | string;

export const routeTitles = {
    apiTokens: { title: 'API Tokens' },
    dashboard: { title: 'Command Deck' },
    flow: {
        title: apolloTitle({
            select: (data, { flowId }) =>
                data?.flow?.title && flowId ? `Operation #${flowId} — ${data.flow.title}` : 'Operation',
            useQuery: useFlowQuery,
            variables: ({ flowId }) => (flowId ? { id: flowId } : null),
        }),
    },
    flowReport: { title: 'Operation report' },
    flows: { title: 'Operations' },
    knowledge: {
        title: apolloTitle({
            select: (data, { knowledgeId }) =>
                knowledgeId === 'new' ? 'New knowledge' : data?.knowledgeDocument?.question || 'Knowledge',
            useQuery: useKnowledgeDocumentQuery,
            variables: ({ knowledgeId }) => (!knowledgeId || knowledgeId === 'new' ? null : { id: knowledgeId }),
        }),
    },
    knowledges: { title: 'Knowledge' },
    login: { title: 'Login' },
    newFlow: { title: 'New operation' },
    oauth: { title: 'OAuth' },
    prompt: {
        title: (params: RouteParams) => (params.promptId ? formatPromptId(params.promptId) : 'Prompt'),
    },
    prompts: { title: 'Prompts' },
    provider: {
        title: apolloTitle({
            select: (data, { providerId }) => {
                if (providerId === 'new') {
                    return 'NVIDIA NIM';
                }

                const provider = data?.settingsProviders.userDefined?.find(
                    (candidate) => String(candidate.id) === providerId,
                );

                return provider?.name || 'NVIDIA NIM';
            },
            useQuery: useSettingsProvidersQuery,
            variables: ({ providerId }) => (providerId === 'new' ? null : {}),
        }),
    },
    providers: { title: 'NVIDIA NIM Settings' },
    resources: { title: 'Arsenal' },
    template: {
        title: apolloTitle({
            select: (data, { templateId }) =>
                templateId === 'new' ? 'New playbook' : data?.flowTemplate?.title || 'Playbook',
            useQuery: useFlowTemplateQuery,
            variables: ({ templateId }) => (!templateId || templateId === 'new' ? null : { templateId }),
        }),
    },
    templates: { title: 'Playbooks' },
} as const satisfies Record<string, RouteTitleHandle>;
