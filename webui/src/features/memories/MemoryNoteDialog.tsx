// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { Controller, useForm, useWatch } from "react-hook-form";
import { z } from "zod";

import { MEMORY_KINDS, type MemoryEntry, type MemoryKind } from "@/api/memories";

import { CharacterCountLabel } from "@/common/form";
import { PageLabel } from "@/common/layout";
import { ErrorLabel } from "@/common/status";

import { Button } from "@/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Textarea } from "@/ui/textarea";

import { kindLabel } from "./memoryLabels";

export interface MemoryNoteValues {
    kind: MemoryKind;
    content: string;
}

interface MemoryNoteDialogProps {
    open: boolean;
    entry?: MemoryEntry;
    maxChars: number;
    isSaving: boolean;
    error?: string;
    onOpenChange: (open: boolean) => void;
    onSave: (values: MemoryNoteValues) => void;
}

function noteSchema(maxChars: number) {
    return z.object({
        kind: z.enum(MEMORY_KINDS as [MemoryKind, ...MemoryKind[]]),
        content: z.string().trim().min(1, "Write the note.").max(maxChars, `Keep the note under ${maxChars} characters.`),
    });
}

export function MemoryNoteDialog({ open, entry, maxChars, isSaving, error, onOpenChange, onSave }: Readonly<MemoryNoteDialogProps>) {
    const {
        register,
        control,
        handleSubmit,
        reset,
        formState: { errors },
    } = useForm<MemoryNoteValues>({
        resolver: zodResolver(noteSchema(maxChars)),
        defaultValues: { kind: entry?.kind ?? "preference", content: entry?.content ?? "" },
    });
    const content = useWatch({ control, name: "content" });

    useEffect(() => {
        if (open) {
            reset({ kind: entry?.kind ?? "preference", content: entry?.content ?? "" });
        }
    }, [open, entry, reset]);

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="sm:max-w-xl">
                <DialogHeader>
                    <DialogTitle>{entry ? "Edit note" : "Add a note"}</DialogTitle>
                    <DialogDescription>{entry ? "Your version replaces this note for every agent. Agents can't change or forget a note you wrote." : "Tell your agents something about you to remember in every conversation."}</DialogDescription>
                </DialogHeader>
                <form onSubmit={handleSubmit(onSave)} className="space-y-4 py-2">
                    <div>
                        <PageLabel required>Kind</PageLabel>
                        <Controller
                            control={control}
                            name="kind"
                            render={({ field }) => (
                                <Select value={field.value} onValueChange={field.onChange}>
                                    <SelectTrigger aria-label="Kind">
                                        <SelectValue />
                                    </SelectTrigger>
                                    <SelectContent>
                                        {MEMORY_KINDS.map(k => (
                                            <SelectItem key={k} value={k}>
                                                {kindLabel(k)}
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                            )}
                        />
                    </div>
                    <div>
                        <PageLabel required>Note</PageLabel>
                        <Textarea {...register("content")} aria-label="Note" rows={4} placeholder="For example: I prefer answers as tables, in metric units." />
                        {errors.content ? <ErrorLabel message={errors.content.message} /> : <CharacterCountLabel currentLength={content?.length} maxLength={maxChars} />}
                    </div>
                    {error && <ErrorLabel message={error} />}
                    <div className="flex justify-end gap-2">
                        <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>
                            Cancel
                        </Button>
                        <Button type="submit" disabled={isSaving}>
                            Save
                        </Button>
                    </div>
                </form>
            </DialogContent>
        </Dialog>
    );
}
