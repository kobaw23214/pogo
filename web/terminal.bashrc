# Only the interactive Web terminal uses this file. Set the default prompt
# before reading the user's .bashrc, but don't alias names it may define.
export TERM=xterm-256color COLORTERM=truecolor
if [[ -z ${NO_COLOR-} ]]; then
    PS1='\[\e[1;32m\]\u@\h\[\e[0m\]:\[\e[1;34m\]\w\[\e[0m\]\$ '
fi
if [[ -r ~/.bashrc ]]; then
    . ~/.bashrc
fi
[[ -z ${NO_COLOR-} ]] || return 0

# Use the platform's TTY-aware colours. Redirections stay plain.
case $OSTYPE in
    linux-gnu*)
        if [[ $(type -t ls) == file ]]; then alias ls='ls --color=auto'; fi
        if [[ $(type -t grep) == file ]]; then alias grep='grep --color=auto'; fi
        if [[ -z ${LS_COLORS-} ]]; then
            export LS_COLORS='di=1;34:ln=1;36:ex=1;32:or=1;31:*.zip=1;35:*.tar=1;35:*.gz=1;35:*.xz=1;35:*.tgz=1;35:*.7z=1;35'
        fi
        ;;
    darwin*|freebsd*) export CLICOLOR=1 ;;
esac
