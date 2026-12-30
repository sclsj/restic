# Stable 3 review

This workflow builds an unpublished universal review binary from the code patch on a clean Stable 2 tree. It never tags, publishes, changes a release branch or uses a live storage account.

Use only the final `v3-review-verified` artifact after all jobs pass. The intermediate `review-inputs` artifact also contains a separate build of Stable 2 for compatibility checks. It is test input. The standalone package contains the signed executable. Check the binary and ZIP digests against SHA256SUMS.

The release binary performs the ordinary indexed invocations and restores. A separately compiled test program supplies an identical pinned UUID for the forced control, the fork comparison and interruption injection. The recovery case also verifies an acknowledged repository write whose local head installation was interrupted. The transition case uses an empty rclone configuration, disposable local paths and the OneDriveB tuning profile. Stable 2 writes the ordinary resumable parent and independently restores each successor.

The workflow requires the exact supported macOS builds for indexed operation. The universal deployment target of macOS 12 does not qualify indexed operation on Monterey or Intel. Retain the default guarded backup for systems outside the supported scope.
