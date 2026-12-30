from src.greet import greet


def test_greet_name() -> None:
    assert greet("Ada") == "Hello, Ada!"


def test_greet_world() -> None:
    assert greet("world") == "Hello, world!"
