complete -c repos -f

complete -c repos -n '__fish_use_subcommand' -a list -d 'List configured repositories'
complete -c repos -n '__fish_use_subcommand' -a status -d 'Inspect live refs without modifying checkouts'
complete -c repos -n '__fish_use_subcommand' -a plan -d 'Preview fast-forward updates'
complete -c repos -n '__fish_use_subcommand' -a pull -d 'Fast-forward from the Git remote without publishing'
complete -c repos -n '__fish_use_subcommand' -a sync -d 'Apply fast-forward updates'
complete -c repos -n '__fish_use_subcommand' -a completion -d 'Print a shell completion script'
complete -c repos -n '__fish_use_subcommand' -a version -d 'Print the version'

complete -c repos -l config -r -d 'Config file'
complete -c repos -s h -l help -d 'Show help'

for sub in status plan pull sync
    complete -c repos -n "__fish_seen_subcommand_from $sub" -a '(repos list 2>/dev/null)' -d 'Configured repository'
    complete -c repos -n "__fish_seen_subcommand_from $sub" -l checkout -x -a '(repos list 2>/dev/null)' -d 'Include only this SSH checkout'
end

complete -c repos -n '__fish_seen_subcommand_from list status' -l json -d 'Write JSON to stdout'
complete -c repos -n '__fish_seen_subcommand_from status' -l pending -d 'Show only repos with pending updates or blockers'

for sub in pull sync
    complete -c repos -n "__fish_seen_subcommand_from $sub" -l all -d 'Apply to all configured repos'
    complete -c repos -n "__fish_seen_subcommand_from $sub" -l no-hooks -d 'Skip post-sync hooks'
end

complete -c repos -n '__fish_seen_subcommand_from completion' -a 'zsh bash fish'
