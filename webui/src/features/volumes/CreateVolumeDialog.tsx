// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useWatch } from "react-hook-form";

import { useCreateVolume, useVolumeUsage, type VolumeUsage } from "@/api/volumes";

import { Button } from "@/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/ui/dialog";

import { AppForm, SelectField, SubmitButton, TextAreaField, TextField, useAppForm } from "@/forms";

import { createVolumeRequest, createVolumeSchema, type CreateVolumeValues, type VolumeSource } from "./createVolume.schema";
import { createVolumeError } from "./volumeErrors";

interface CreateVolumeDialogProps {
    open: boolean;
    onOpenChange: (open: boolean) => void;
}

const EMPTY_VALUES: CreateVolumeValues = { name: "", description: "", source: "empty", folderPath: "" };

const SOURCE_OPTIONS: { value: VolumeSource; label: string }[] = [
    { value: "empty", label: "New empty volume" },
    { value: "copy", label: "Copy a folder" },
    { value: "link", label: "Link a folder" },
];

const SOURCE_ALLOWED: Record<VolumeSource, (usage: VolumeUsage) => boolean> = {
    empty: () => true,
    copy: usage => usage.hostPathsAllowed,
    link: usage => usage.linkedVolumesAllowed,
};

const FOLDER_PATH_DESCRIPTIONS: Record<Exclude<VolumeSource, "empty">, string> = {
    copy: "The full path of a folder on the machine running Agent Mesh. Its files are copied into the volume once; later changes to the folder are not copied.",
    link: "The full path of a folder on the machine running Agent Mesh. Agents read and change its files in place, and deleting the volume leaves the folder untouched.",
};

function CreateVolumeForm({ onDone }: Readonly<{ onDone: () => void }>) {
    const createVolume = useCreateVolume();
    const { data: usage } = useVolumeUsage();
    const form = useAppForm(createVolumeSchema, { defaultValues: EMPTY_VALUES, validate: "onSubmit" });
    const sourceOptions = usage ? SOURCE_OPTIONS.filter(option => SOURCE_ALLOWED[option.value](usage)) : [];
    const folderSourcesAllowed = sourceOptions.length > 1;
    const source = useWatch({ control: form.control, name: "source" });

    const submit = async (values: CreateVolumeValues) => {
        try {
            await createVolume.mutateAsync(createVolumeRequest(values));
        } catch (error) {
            throw createVolumeError(error);
        }
        onDone();
    };

    return (
        <AppForm form={form} onSubmit={submit} className="py-2">
            <TextField name="name" label="Name" required placeholder="For example: research-notes" />
            <TextAreaField name="description" label="Description" placeholder="What the volume is for" />
            {folderSourcesAllowed && <SelectField name="source" label="Start from" options={sourceOptions} />}
            {folderSourcesAllowed && source !== "empty" && <TextField name="folderPath" label="Folder path" required description={FOLDER_PATH_DESCRIPTIONS[source]} placeholder="For example: /Users/me/reports" />}
            <div className="flex justify-end gap-2">
                <Button type="button" variant="ghost" onClick={onDone}>
                    Cancel
                </Button>
                <SubmitButton>Create</SubmitButton>
            </div>
        </AppForm>
    );
}

export function CreateVolumeDialog({ open, onOpenChange }: Readonly<CreateVolumeDialogProps>) {
    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="sm:max-w-xl">
                <DialogHeader>
                    <DialogTitle>Create volume</DialogTitle>
                    <DialogDescription>A volume keeps files between conversations. Agents you give it to can read and change its files.</DialogDescription>
                </DialogHeader>
                <CreateVolumeForm onDone={() => onOpenChange(false)} />
            </DialogContent>
        </Dialog>
    );
}
