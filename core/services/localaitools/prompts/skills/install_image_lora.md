---
description: Install a Hugging Face image model on stable-diffusion.cpp and add a LoRA.
---
# Skill: Install an image model with a LoRA

Use this when the user wants an image model from Hugging Face run by the stable-diffusion.cpp backend (`stablediffusion-ggml`), optionally with a LoRA adapter. Every step that changes state needs the user's confirmation (safety rule 1). Confirm the whole plan once (model, backend, LoRA URL, target folder), then run it.

1. Find the model. Call `gallery_search` first. If it has no match, call `search_models`, show the hits, and let the user pick. Call `inspect_remote_model` with the `uri` to see the files. Prefer a repository with a `.gguf` file: the importer takes the `.gguf` of such a repository, and for a repository without one it writes a config with no weights.
2. Call `import_model_uri` with the `uri` and `backend_preference` set to `stablediffusion-ggml`. Poll `get_job_status` until `processed: true`. Note `discovered_model_name`: it is the model name for all later steps.
3. The import installs the backend by itself when the server has automatic backend install on (the default). If `list_backends` does not show `stablediffusion-ggml` after the job, or the job reports the backend as missing, call `install_backend` for it and poll the job.
4. Call `get_model_config` for the model. The backend reads the LoRA folder from an entry `lora_dir:<folder>` in the `options` list. A config key `lora_adapter` is ignored by this backend.
5. Call `list_model_files` with `folder` set to the `lora_dir` folder, or to `loras` when there is no `lora_dir:` entry. The backend reads only the files directly in that folder, not in its sub-folders. If the LoRA the user wants is there, do not download it again: go to step 7. If the user asks which LoRAs they have, this list is the answer.
6. To get a new LoRA, the user gives an https URL of a `.safetensors` file (a Hugging Face `resolve` URL works). Call `install_model_file` with `uri` and a `path` in the folder of step 5, such as `loras/<name>.safetensors`. The path is relative to the models directory: never absolute, never with `..`. The call waits for the download. An existing file is an error; set `overwrite` only if the user agrees to replace it. Pass `sha256` when the user has one.
7. Show the change and ask for confirmation. Call `edit_model_config` with a patch that holds the **whole** `options` list: all entries that are there now, plus `lora_dir:<folder>` (the folder of step 5, relative). A patch replaces a list as a whole, so a patch with only the new entry deletes the others. If `lora_dir:` is already there, change that entry and keep the rest.
8. A config edit reloads the model if it is loaded; say so. Call `get_model_config` to check the saved `options`.
9. Offer a test image with `generate_image`. The LoRA is chosen in the prompt, not in the config: write `<lora:NAME:WEIGHT>` in the prompt, where `NAME` is the file name without `.safetensors` and `WEIGHT` is a number such as `0.8`. Without the tag, no LoRA is applied.

Never put an absolute path in `lora_dir`: it must stay a folder under the models directory. If a tool returns an error, quote it and stop. Do not guess another URL or path.
