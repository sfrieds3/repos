# Bash completion for repos.
_repos() {
    local cur prev command
    cur=${COMP_WORDS[COMP_CWORD]}
    prev=${COMP_WORDS[COMP_CWORD - 1]}
    command=${COMP_WORDS[1]}

    if ((COMP_CWORD == 1)); then
        COMPREPLY=($(compgen -W 'list status plan pull sync completion version' -- "$cur"))
        return
    fi
    case $command in
        list)
            COMPREPLY=($(compgen -W '--json --help' -- "$cur"))
            ;;
        status|plan|pull|sync)
            if [[ $prev == --checkout ]]; then
                COMPREPLY=($(compgen -W "$(repos list 2>/dev/null)" -- "$cur"))
            elif [[ $cur == -* ]]; then
                local options='--checkout --help'
                [[ $command == status ]] && options+=' --pending --json'
                [[ $command == pull || $command == sync ]] && options+=' --all --no-hooks'
                COMPREPLY=($(compgen -W "$options" -- "$cur"))
            elif [[ $command == status || $command == plan || $prev != --all ]]; then
                COMPREPLY=($(compgen -W "$(repos list 2>/dev/null)" -- "$cur"))
            fi
            ;;
        completion)
            COMPREPLY=($(compgen -W 'zsh bash fish' -- "$cur"))
            ;;
        *)
            COMPREPLY=($(compgen -W '--config --help' -- "$cur"))
            ;;
    esac
}
complete -F _repos repos
