// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useContext, useEffect, useState } from "react";
import { Brain, Check, EyeOff, MoreHorizontal, Pencil, Plus, Trash2, X } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { type MemoryEntry, useCreateMemory, useDeleteMemory, useEraseMemories, useMemories, useMemoryAudit, useMemoryReviews, useMemorySettings, useReviewMemory, useUpdateMemory, useUpdateMemorySettings } from "@/api/memories";

import { useChatContext, useUserContext } from "@/providers/contexts";
import { ConfigContext } from "@/providers/contexts/ConfigContext";

import { useIsAgentMemoryEnabled } from "@/hooks/useIsAgentMemoryEnabled";

import { ConfirmationDialog } from "@/common/dialogs/ConfirmationDialog";

import { getErrorMessage } from "@/utils/api";
import { SCOPES } from "@/utils/scopes";

import { Header, PageLayout } from "@/common";
import {
    Badge,
    Button,
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuTrigger,
    LifecycleBadge,
    Progress,
    Spinner,
    Switch,
    Table,
    TableBody,
    TableCell,
    TableHead,
    TableHeader,
    TableRow,
    Tabs,
    TabsContent,
    TabsList,
    TabsTrigger,
    Tooltip,
    TooltipContent,
    TooltipTrigger,
} from "@/ui";

import { actionLabel, actorLabel, kindLabel, sourceLabel } from "./memoryLabels";
import { MemoryNoteDialog, type MemoryNoteValues } from "./MemoryNoteDialog";

function Loading() {
    return (
        <div className="flex items-center justify-center py-12">
            <Spinner size="large" variant="muted" />
        </div>
    );
}

function LoadError({ what }: Readonly<{ what: string }>) {
    return <p className="py-8 text-center text-sm text-(--error-text-wMain)">Failed to load {what}.</p>;
}

function MemoryControls() {
    const { addNotification } = useChatContext();
    const { data: settings, isLoading: settingsLoading, isError: settingsError, refetch: refetchSettings } = useMemorySettings();
    const updateSettings = useUpdateMemorySettings((error, enabled) => addNotification(getErrorMessage(error, "Memory could not be turned " + (enabled ? "on" : "off") + "."), "warning"));
    const erase = useEraseMemories();
    const [eraseOpen, setEraseOpen] = useState(false);
    if (settingsError) {
        return (
            <div className="flex flex-col items-center gap-2 rounded-lg border p-4">
                <LoadError what="your memory settings" />
                <Button variant="outline" size="sm" onClick={() => refetchSettings()}>
                    Try again
                </Button>
            </div>
        );
    }
    if (settingsLoading || !settings) return null;
    const changeEnabled = (enabled: boolean) => updateSettings.mutate(enabled);
    const openErase = () => {
        erase.reset();
        setEraseOpen(true);
    };
    const used = settings.maxTotalChars > 0 ? (settings.usedChars / settings.maxTotalChars) * 100 : 0;
    return (
        <div className="flex flex-col gap-4 rounded-lg border p-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
                <label className="flex cursor-pointer items-center gap-3">
                    <Switch checked={settings.enabled} disabled={updateSettings.isPending} onCheckedChange={changeEnabled} aria-label="Agent memory" />
                    <span className="flex flex-col">
                        <span className="text-sm font-semibold">{settings.enabled ? "Memory is on" : "Memory is off"}</span>
                        <span className="text-xs text-(--secondary-text-wMain)">
                            {settings.enabled ? "Your agents remember what you tell them across conversations." : "Agents neither read nor save anything about you. Your notes stay until you delete them."}
                        </span>
                    </span>
                </label>
                <Button variant="outline" size="sm" onClick={openErase} disabled={erase.isPending}>
                    <Trash2 className="mr-1.5 size-4" />
                    Erase all
                </Button>
            </div>
            <div className="flex flex-col gap-1">
                <Progress value={used} />
                <span className="text-xs text-(--secondary-text-wMain)">
                    {settings.usedEntries} of {settings.maxEntries} notes · {settings.usedChars.toLocaleString()} of {settings.maxTotalChars.toLocaleString()} characters
                </span>
            </div>
            <ConfirmationDialog
                open={eraseOpen}
                title="Erase all memory"
                description="This permanently deletes everything your agents remember about you, and the notes your conversations saved to projects or proposed as agent knowledge. A conversation already running can't write them back. This can't be undone."
                actionLabels={{ confirm: "Erase all", cancel: "Cancel" }}
                content={erase.error ? <p className="text-sm text-(--error-text-wMain)">{getErrorMessage(erase.error, "Your memory could not be erased. Nothing was confirmed deleted; try again.")}</p> : undefined}
                isLoading={erase.isPending}
                onOpenChange={open => {
                    if (!erase.isPending) setEraseOpen(open);
                }}
                onConfirm={() => erase.mutateAsync().then(() => undefined)}
            />
        </div>
    );
}

function NotesSection() {
    const { addNotification } = useChatContext();
    const { data, isLoading, isError } = useMemories();
    const { data: settings } = useMemorySettings();
    const createMemory = useCreateMemory();
    const updateMemory = useUpdateMemory();
    const deleteMemory = useDeleteMemory(error => addNotification(getErrorMessage(error, "The note could not be deleted."), "warning"));
    const [editing, setEditing] = useState<MemoryEntry | undefined>();
    const [dialogOpen, setDialogOpen] = useState(false);
    const saving = editing ? updateMemory : createMemory;
    const memoryOff = settings !== undefined && !settings.enabled;
    const notes = data?.data ?? [];
    const liveEditing = editing ? notes.find(n => n.id === editing.id) : undefined;
    const editedNoteChanged = dialogOpen && editing !== undefined && liveEditing?.version !== editing.version;

    useEffect(() => {
        if (editedNoteChanged) {
            addNotification("That note changed while you were editing it. Open it again to see the new version.", "warning");
        }
    }, [editedNoteChanged, addNotification]);

    const openDialog = (entry?: MemoryEntry) => {
        createMemory.reset();
        updateMemory.reset();
        setEditing(entry);
        setDialogOpen(true);
    };

    const onSave = (values: MemoryNoteValues) => {
        const done = { onSuccess: () => setDialogOpen(false) };
        if (editing) {
            updateMemory.mutate({ id: editing.id, body: { version: editing.version, kind: values.kind, content: values.content } }, done);
        } else {
            createMemory.mutate(values, done);
        }
    };

    let body: ReactNode;
    if (isLoading) {
        body = <Loading />;
    } else if (isError) {
        body = <LoadError what="your memory" />;
    } else if (notes.length === 0) {
        body = <p className="py-8 text-center text-sm text-(--secondary-text-wMain)">Nothing remembered yet. Tell an agent "remember that…", or add a note.</p>;
    } else {
        body = (
            <Table>
                <TableHeader>
                    <TableRow>
                        <TableHead>Note</TableHead>
                        <TableHead className="w-32">Kind</TableHead>
                        <TableHead className="w-56">Source</TableHead>
                        <TableHead className="w-10" />
                    </TableRow>
                </TableHeader>
                <TableBody>
                    {notes.map(n => (
                        <TableRow key={n.id}>
                            <TableCell className="whitespace-normal">
                                <span className="flex items-start gap-2">
                                    {n.content}
                                    {!n.inDigest && (
                                        <Tooltip>
                                            <TooltipTrigger asChild>
                                                <EyeOff aria-label="Search only" className="mt-0.5 size-4 shrink-0 text-(--secondary-text-wMain)" />
                                            </TooltipTrigger>
                                            <TooltipContent>Saved while the agent was reading a tool result, so agents find it only when they search.</TooltipContent>
                                        </Tooltip>
                                    )}
                                </span>
                            </TableCell>
                            <TableCell>
                                <Badge variant="secondary">{kindLabel(n.kind)}</Badge>
                            </TableCell>
                            <TableCell className="text-xs text-(--secondary-text-wMain)">
                                <span className="flex flex-col">
                                    {sourceLabel(n)}
                                    <span>{new Date(n.updatedAt).toLocaleString()}</span>
                                </span>
                            </TableCell>
                            <TableCell className="text-right">
                                <DropdownMenu>
                                    <DropdownMenuTrigger asChild>
                                        <Button variant="ghost" size="icon" className="size-7" aria-label="Note actions">
                                            <MoreHorizontal className="size-4" />
                                        </Button>
                                    </DropdownMenuTrigger>
                                    <DropdownMenuContent align="end">
                                        <DropdownMenuItem disabled={memoryOff} onClick={() => openDialog(n)}>
                                            <Pencil className="mr-2 size-4" />
                                            Edit
                                        </DropdownMenuItem>
                                        <DropdownMenuItem disabled={deleteMemory.isPending} onClick={() => deleteMemory.mutate(n.id)}>
                                            <Trash2 className="mr-2 size-4" />
                                            Delete
                                        </DropdownMenuItem>
                                    </DropdownMenuContent>
                                </DropdownMenu>
                            </TableCell>
                        </TableRow>
                    ))}
                </TableBody>
            </Table>
        );
    }

    return (
        <div className="flex flex-col gap-4">
            <MemoryControls />
            <div className="flex items-center justify-between">
                <h3 className="text-sm font-semibold">What your agents remember about you</h3>
                <Button size="sm" disabled={memoryOff} onClick={() => openDialog()}>
                    <Plus className="mr-1.5 size-4" />
                    Add note
                </Button>
            </div>
            {memoryOff && <p className="-mt-2 text-xs text-(--secondary-text-wMain)">Turn memory on to add or edit notes.</p>}
            {body}
            <MemoryNoteDialog
                open={dialogOpen && !editedNoteChanged}
                entry={editing}
                maxChars={settings?.maxEntryChars ?? 500}
                isSaving={saving.isPending}
                error={saving.error ? getErrorMessage(saving.error, "The note could not be saved.") : undefined}
                onOpenChange={setDialogOpen}
                onSave={onSave}
            />
        </div>
    );
}

function ActivitySection() {
    const { data, isLoading, isError } = useMemoryAudit();
    const events = data?.data ?? [];
    if (isLoading) return <Loading />;
    if (isError) return <LoadError what="memory activity" />;
    if (events.length === 0) return <p className="py-8 text-center text-sm text-(--secondary-text-wMain)">No changes yet.</p>;
    return (
        <Table>
            <TableHeader>
                <TableRow>
                    <TableHead>What happened</TableHead>
                    <TableHead>By</TableHead>
                    <TableHead>When</TableHead>
                </TableRow>
            </TableHeader>
            <TableBody>
                {events.map(ev => (
                    <TableRow key={ev.id}>
                        <TableCell>
                            {actionLabel(ev)}
                            {ev.scope && ev.scope !== "user" && <span className="ml-2 text-xs text-(--secondary-text-wMain)">({ev.scope})</span>}
                        </TableCell>
                        <TableCell>{actorLabel(ev)}</TableCell>
                        <TableCell className="whitespace-nowrap text-(--secondary-text-wMain)">{new Date(ev.at).toLocaleString()}</TableCell>
                    </TableRow>
                ))}
            </TableBody>
        </Table>
    );
}

function ReviewSection() {
    const { addNotification } = useChatContext();
    const { data, isLoading, isError } = useMemoryReviews();
    const review = useReviewMemory(error => addNotification(getErrorMessage(error, "The decision could not be saved. The proposal may have changed; the list is refreshed."), "warning"));
    const [rejecting, setRejecting] = useState<MemoryEntry | null>(null);
    const pending = data?.data ?? [];
    const live = rejecting ? pending.find(entry => entry.id === rejecting.id) : undefined;
    const decidedElsewhere = rejecting !== null && data !== undefined && live?.version !== rejecting.version;
    useEffect(() => {
        if (decidedElsewhere) {
            setRejecting(null);
            addNotification("That proposal was decided by someone else; the list is refreshed.", "warning");
        }
    }, [decidedElsewhere, addNotification]);
    if (isLoading) return <Loading />;
    if (isError && !data) return <LoadError what="the review queue" />;
    if (pending.length === 0) return <p className="py-8 text-center text-sm text-(--secondary-text-wMain)">No agent knowledge is waiting for review or approved.</p>;
    const decide = (entry: MemoryEntry, state: "approved" | "rejected") => review.mutate({ id: entry.id, body: { agentName: entry.agentName ?? "", version: entry.version, state } });
    const revoking = rejecting?.reviewState === "approved";
    return (
        <div className="flex flex-col gap-3">
            <ConfirmationDialog
                open={rejecting !== null && !decidedElsewhere}
                title={revoking ? "Revoke approved knowledge" : "Reject this proposal"}
                description={
                    revoking
                        ? `Every user's conversations with ${rejecting?.agentName ?? "the agent"} stop seeing this note straight away, and it cannot be approved again. The same text cannot be proposed again for 30 days: "${rejecting?.content ?? ""}"`
                        : `This proposal for ${rejecting?.agentName ?? "the agent"} is dropped for good and cannot be proposed again for 30 days: "${rejecting?.content ?? ""}"`
                }
                actionLabels={{ confirm: revoking ? "Revoke" : "Reject", cancel: "Cancel" }}
                onOpenChange={open => {
                    if (!open) setRejecting(null);
                }}
                onConfirm={() => {
                    if (rejecting) decide(rejecting, "rejected");
                }}
            />
            <p className="text-sm text-(--secondary-text-wMain)">Conversations proposed these how-to notes for everyone who uses the agent. Once approved, every user's conversations with that agent see them until you revoke them.</p>
            <Table>
                <TableHeader>
                    <TableRow>
                        <TableHead>Proposed knowledge</TableHead>
                        <TableHead className="w-40">Agent</TableHead>
                        <TableHead className="w-48" />
                    </TableRow>
                </TableHeader>
                <TableBody>
                    {pending.map(entry => (
                        <TableRow key={entry.id}>
                            <TableCell className="whitespace-normal">{entry.content}</TableCell>
                            <TableCell>{entry.agentName}</TableCell>
                            <TableCell className="text-right">
                                {entry.reviewState === "approved" ? (
                                    <span className="inline-flex items-center gap-2">
                                        <Badge variant="secondary">Approved</Badge>
                                        <Button size="sm" variant="outline" aria-label={`Revoke knowledge for ${entry.agentName}: ${entry.content}`} disabled={review.isPending} onClick={() => setRejecting(entry)}>
                                            <X className="mr-1 size-4" />
                                            Revoke
                                        </Button>
                                    </span>
                                ) : (
                                    <span className="inline-flex gap-2">
                                        <Button size="sm" variant="outline" aria-label={`Reject proposal for ${entry.agentName}: ${entry.content}`} disabled={review.isPending} onClick={() => setRejecting(entry)}>
                                            <X className="mr-1 size-4" />
                                            Reject
                                        </Button>
                                        <Button size="sm" aria-label={`Approve proposal for ${entry.agentName}: ${entry.content}`} disabled={review.isPending} onClick={() => decide(entry, "approved")}>
                                            <Check className="mr-1 size-4" />
                                            Approve
                                        </Button>
                                    </span>
                                )}
                            </TableCell>
                        </TableRow>
                    ))}
                </TableBody>
            </Table>
        </div>
    );
}

export function MemoriesPage() {
    const navigate = useNavigate();
    const config = useContext(ConfigContext);
    const enabled = useIsAgentMemoryEnabled();
    const { hasScope } = useUserContext();
    const canReview = hasScope(SCOPES.memory.read) && hasScope(SCOPES.memory.update);

    useEffect(() => {
        if (!enabled && config !== null) {
            navigate("/chat", { replace: true });
        }
    }, [enabled, config, navigate]);

    return (
        <PageLayout>
            <Header
                title={
                    <span className="inline-flex items-center gap-2">
                        <Brain className="size-5" />
                        Memories <LifecycleBadge variant="transparent">EXPERIMENTAL</LifecycleBadge>
                    </span>
                }
            />
            <div className="flex flex-1 flex-col overflow-y-auto px-4 py-6 sm:px-8">
                <div className="mx-auto flex w-full max-w-4xl flex-col gap-6">
                    <Tabs defaultValue="notes" variant="underline">
                        <TabsList>
                            <TabsTrigger value="notes">About you</TabsTrigger>
                            <TabsTrigger value="activity">Activity</TabsTrigger>
                            {canReview && <TabsTrigger value="review">Agent knowledge</TabsTrigger>}
                        </TabsList>
                        <TabsContent value="notes" className="pt-4">
                            <NotesSection />
                        </TabsContent>
                        <TabsContent value="activity" className="pt-4">
                            <ActivitySection />
                        </TabsContent>
                        {canReview && (
                            <TabsContent value="review" className="pt-4">
                                <ReviewSection />
                            </TabsContent>
                        )}
                    </Tabs>
                </div>
            </div>
        </PageLayout>
    );
}
