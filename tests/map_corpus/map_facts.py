"""Separate invocation provenance from the facts compared across settings."""


def map_facts(document):
    return {key: value for key, value in document.items() if key != "effective_settings"}
