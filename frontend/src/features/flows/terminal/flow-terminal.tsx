import { zodResolver } from '@hookform/resolvers/zod';
import '@xterm/xterm/css/xterm.css';
import debounce from 'lodash/debounce';
import { ChevronDown, ChevronUp, ListFilter, Search, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';

import Terminal from '@/components/shared/terminal';
import { Button } from '@/components/ui/button';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty';
import { Form, FormControl, FormField } from '@/components/ui/form';
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group';
import { cn } from '@/lib/utils';
import { useFlow } from '@/providers/flow-provider';

import FlowTasksDropdown from '../flow-tasks-dropdown';

const searchFormSchema = z.object({
    filter: z
        .object({
            subtaskIds: z.array(z.string()),
            taskIds: z.array(z.string()),
        })
        .optional(),
    search: z.string(),
});

function FlowTerminal() {
    const { flowData, flowId } = useFlow();

    const terminalLogs = useMemo(() => flowData?.terminalLogs ?? [], [flowData?.terminalLogs]);
    const [debouncedSearchValue, setDebouncedSearchValue] = useState('');
    const terminalRef = useRef<null | { findNext: () => void; findPrevious: () => void }>(null);

    const form = useForm<z.infer<typeof searchFormSchema>>({
        defaultValues: {
            filter: {
                subtaskIds: [],
                taskIds: [],
            },
            search: '',
        },
        resolver: zodResolver(searchFormSchema),
    });

    const searchValue = form.watch('search');
    const filter = form.watch('filter');

    const debouncedUpdateSearch = useMemo(
        () =>
            debounce((value: string) => {
                setDebouncedSearchValue(value);
            }, 500),
        [],
    );

    useEffect(() => {
        debouncedUpdateSearch(searchValue);

        return () => {
            debouncedUpdateSearch.cancel();
        };
    }, [searchValue, debouncedUpdateSearch]);

    useEffect(() => {
        return () => {
            debouncedUpdateSearch.cancel();
        };
    }, [debouncedUpdateSearch]);

    useEffect(() => {
        form.reset({
            filter: {
                subtaskIds: [],
                taskIds: [],
            },
            search: '',
        });
        setDebouncedSearchValue('');
        debouncedUpdateSearch.cancel();
    }, [flowId, form, debouncedUpdateSearch]);

    const hasActiveFilters = useMemo(() => {
        const hasSearch = !!searchValue.trim();
        const hasTaskFilters = !!(filter?.taskIds?.length || filter?.subtaskIds?.length);

        return hasSearch || hasTaskFilters;
    }, [searchValue, filter]);

    const logsBySubtask = useMemo(() => {
        const search = debouncedSearchValue.toLowerCase().trim();

        let filtered = terminalLogs;

        if (filter?.taskIds?.length || filter?.subtaskIds?.length) {
            const selectedTaskIds = new Set(filter.taskIds ?? []);
            const selectedSubtaskIds = new Set(filter.subtaskIds ?? []);

            filtered = filtered.filter((log) => {
                if (log.taskId && selectedTaskIds.has(log.taskId)) return true;
                if (log.subtaskId && selectedSubtaskIds.has(log.subtaskId)) return true;
                return false;
            });
        }

        const grouped = new Map<string, string[]>();
        for (const log of filtered) {
            if (search && !log.text.toLowerCase().includes(search)) continue;
            const key = log.subtaskId ? log.subtaskId.toString() : 'main';
            if (!grouped.has(key)) grouped.set(key, []);
            grouped.get(key)!.push(log.text);
        }
        if (grouped.size === 0 && !filter?.taskIds?.length && !filter?.subtaskIds?.length) {
            grouped.set('main', []);
        }

        return grouped;
    }, [terminalLogs, debouncedSearchValue, filter]);

    const handleFindNext = () => {
        if (terminalRef.current && debouncedSearchValue.trim()) {
            terminalRef.current.findNext();
        }
    };

    const handleFindPrevious = () => {
        if (terminalRef.current && debouncedSearchValue.trim()) {
            terminalRef.current.findPrevious();
        }
    };

    const handleClearSearch = () => {
        form.reset({ search: '' });
        setDebouncedSearchValue('');
        debouncedUpdateSearch.cancel();
    };

    const handleResetFilters = () => {
        form.reset({
            filter: {
                subtaskIds: [],
                taskIds: [],
            },
            search: '',
        });
        setDebouncedSearchValue('');
        debouncedUpdateSearch.cancel();
    };

    const hasSearchValue = !!debouncedSearchValue.trim();
    const hasLogs = logsBySubtask.size > 0;

    const [gridStyle, gridClassName] = useMemo(() => {
        const size = Math.max(1, logsBySubtask.size);
        const cols = Math.ceil(Math.sqrt(size));
        const rows = Math.ceil(size / cols);

        return [
            {
                gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`,
                gridTemplateRows: `repeat(${rows}, minmax(0, 1fr))`,
            },
            'flex-1 min-h-0 grid gap-2',
        ];
    }, [logsBySubtask.size]);

    return (
        <div className="flex size-full flex-col gap-4">
            <div className="bg-background sticky top-0 z-10 pr-4">
                <Form {...form}>
                    <div className="flex gap-2 p-px">
                        <FormField
                            control={form.control}
                            name="search"
                            render={({ field }) => (
                                <FormControl>
                                    <InputGroup className="flex-1">
                                        <InputGroupAddon>
                                            <Search />
                                        </InputGroupAddon>
                                        <InputGroupInput
                                            {...field}
                                            autoComplete="off"
                                            placeholder="Search terminal logs..."
                                            type="text"
                                        />
                                        <InputGroupAddon align="inline-end">
                                            {hasSearchValue && (
                                                <>
                                                    <InputGroupButton
                                                        onClick={handleFindPrevious}
                                                        size="icon-xs"
                                                        title="Previous match"
                                                        type="button"
                                                    >
                                                        <ChevronUp className="size-4" />
                                                    </InputGroupButton>
                                                    <InputGroupButton
                                                        onClick={handleFindNext}
                                                        size="icon-xs"
                                                        title="Next match"
                                                        type="button"
                                                    >
                                                        <ChevronDown className="size-4" />
                                                    </InputGroupButton>
                                                </>
                                            )}
                                            {field.value && (
                                                <InputGroupButton
                                                    onClick={handleClearSearch}
                                                    size="icon-xs"
                                                    title="Clear search"
                                                    type="button"
                                                >
                                                    <X className="size-4" />
                                                </InputGroupButton>
                                            )}
                                        </InputGroupAddon>
                                    </InputGroup>
                                </FormControl>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="filter"
                            render={({ field }) => (
                                <FormControl>
                                    <FlowTasksDropdown
                                        onChange={field.onChange}
                                        value={field.value}
                                    />
                                </FormControl>
                            )}
                        />
                    </div>
                </Form>
            </div>
            <div
                className={cn('w-full', gridClassName, hasActiveFilters && !hasLogs && 'hidden')}
                style={gridStyle}
            >
                {Array.from(logsBySubtask.entries()).map(([key, logs], index) => (
                    <div
                        key={key}
                        className="border-border relative flex min-h-0 flex-col overflow-hidden rounded-md border"
                    >
                        {logsBySubtask.size > 1 && (
                            <div className="bg-background/80 text-muted-foreground border-border absolute top-0 right-0 z-10 rounded-bl-md border-b border-l px-2 py-1 text-xs">
                                {key === 'main' ? 'Main' : `Subtask ${key}`}
                            </div>
                        )}
                        <Terminal
                            className="size-full"
                            logs={logs}
                            ref={index === 0 ? terminalRef : null}
                            searchValue={debouncedSearchValue}
                        />
                    </div>
                ))}
            </div>
            {hasActiveFilters && !hasLogs && (
                <Empty>
                    <EmptyHeader>
                        <EmptyMedia variant="icon">
                            <ListFilter />
                        </EmptyMedia>
                        <EmptyTitle>No terminal logs found</EmptyTitle>
                        <EmptyDescription>Try adjusting your search or filter parameters</EmptyDescription>
                    </EmptyHeader>
                    <EmptyContent>
                        <Button
                            onClick={handleResetFilters}
                            variant="outline"
                        >
                            <X />
                            Reset filters
                        </Button>
                    </EmptyContent>
                </Empty>
            )}
        </div>
    );
}

export default FlowTerminal;
