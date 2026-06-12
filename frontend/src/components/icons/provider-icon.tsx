import type { ComponentType } from 'react';

import type { Provider } from '@/models/provider';

import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { NVIDIA_PROVIDER_NAME } from '@/lib/nvidia';
import { cn } from '@/lib/utils';

import Anthropic from './anthropic';
import Bedrock from './bedrock';
import Custom from './custom';
import DeepSeek from './deepseek';
import Gemini from './gemini';
import GLM from './glm';
import Kimi from './kimi';
import Ollama from './ollama';
import OpenAi from './open-ai';
import Qwen from './qwen';

interface ProviderIconConfig {
    className: string;
    icon: ComponentType<{ className?: string }>;
}

interface ProviderIconProps {
    className?: string;
    provider: null | Provider | undefined;
    tooltip?: string;
}

const providerIcons: Record<string, ProviderIconConfig> = {
    anthropic: { className: 'text-red-500', icon: Anthropic },
    bedrock: { className: 'text-red-500', icon: Bedrock },
    custom: { className: 'text-red-500', icon: Custom },
    deepseek: { className: 'text-red-500', icon: DeepSeek },
    gemini: { className: 'text-red-500', icon: Gemini },
    glm: { className: 'text-red-500', icon: GLM },
    kimi: { className: 'text-red-500', icon: Kimi },
    ollama: { className: 'text-red-500', icon: Ollama },
    openai: { className: 'text-red-500', icon: OpenAi },
    qwen: { className: 'text-red-500', icon: Qwen },
    [NVIDIA_PROVIDER_NAME]: { className: 'text-red-500', icon: Custom },
};
const defaultProviderIcon: ProviderIconConfig = { className: 'text-red-500', icon: Custom };

export function ProviderIcon({ className = 'size-4', provider, tooltip }: ProviderIconProps) {
    if (!provider?.type) {
        return null;
    }

    const { className: defaultClassName, icon: Icon } = providerIcons[provider.type] || defaultProviderIcon;
    const iconElement = <Icon className={cn('shrink-0', defaultClassName, className, tooltip && 'cursor-pointer')} />;

    if (!tooltip) {
        return iconElement;
    }

    return (
        <Tooltip>
            <TooltipTrigger asChild>{iconElement}</TooltipTrigger>
            <TooltipContent>{tooltip}</TooltipContent>
        </Tooltip>
    );
}
