# Release verification

The release is identified by its Git tag, Git commit and registry digest. Run the verification workflow on the candidate commit. The tag workflow first tests the locally built image, then pushes the image to GHCR, removes registry credentials from the runner and verifies that the exact digest pulls and runs anonymously. GitHub Release creation comes after that check. If a freshly created GHCR package is private, set the intended package public in GitHub before rerunning the failed release job.

On an independent host, repeat the released quick start using the attached Compose file and the value in image.txt as LOADTRACE_IMAGE. Compare the release checksums with the attached artifacts. Confirm that the exported report lists the generated run ID and matches the live snapshot. The workflow retains raw observations and sample results.
